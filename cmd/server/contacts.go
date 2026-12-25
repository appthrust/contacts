package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/appthrust/appserver-go/appserver/identity"
	"github.com/appthrust/appserver-go/appserver/link"
	"github.com/appthrust/appserver-go/appserver/pending"
	"github.com/appthrust/appserver-go/appserver/platformclient"
	"github.com/appthrust/contacts/cmd/server/internal/api"
	"github.com/appthrust/contacts/cmd/server/internal/ocr"
	"github.com/appthrust/contacts/cmd/server/internal/registration"
	"github.com/appthrust/contacts/cmd/server/internal/store"
)

const storeOpenTimeout = 30 * time.Second

// ocrPerCard sits just above the 300 s that the AI gateway and the in-Project
// model servers allow one completion, so a slow CPU model is bounded by its
// provider rather than cut short here. A CPU-only gemma3:4b read took 157 s.
const ocrPerCard = 330 * time.Second

var storeRetryInitial = time.Second

// Disconnecting the Virtual Key must not switch to the caller's gateway.
var visionBuild string

type cardReader struct {
	extractor ocr.Extractor
	splitter  ocr.Splitter
	info      api.OCRInfo
	model     *ocr.ModelSelector
}

func configureReader(projectID string, client *http.Client) (cardReader, error) {
	var reader cardReader
	if visionBuild != "" {
		if strings.TrimSpace(os.Getenv("PLATFORM_OIDC_ISSUER")) == "" {
			return reader, errors.New("application Vision requires OIDC login")
		}
		extractor, err := ocr.NewVisionExtractor(visionBuild, projectID, os.Getenv("OPENAI_BASE_URL"), os.Getenv("OPENAI_API_KEY"), nil)
		if err != nil {
			return reader, err
		}
		reader.extractor = extractor
		reader.info = api.OCRInfo{Available: extractor != nil, Extractor: visionBuild, ReleaseModel: ocr.VisionModel(visionBuild)}
		return reader, nil
	}
	origin, releaseModel := os.Getenv("CONTACTS_LLM_URL"), os.Getenv("CONTACTS_LLM_MODEL")
	reader.model = ocr.NewModelSelector(releaseModel)
	extractor, err := ocr.NewGatewayExtractor(origin, reader.model, client)
	if err != nil {
		return reader, err
	}
	reader.extractor = extractor
	reader.splitter, err = ocr.NewGatewaySplitter(origin, reader.model, client)
	reader.info = api.OCRInfo{
		Available: extractor != nil, ReleaseModel: releaseModel, SheetSplit: reader.splitter != nil,
		Probe: api.NewOCRLocalProbe(origin, reader.model.Current, client),
	}
	if extractor != nil {
		reader.info.Extractor = extractor.Name()
	}
	return reader, err
}

type runningStore struct {
	*store.Store
	cancel context.CancelFunc
	done   <-chan struct{}
}

func (s *runningStore) Close() error {
	s.cancel()
	<-s.done
	return s.Store.Close()
}
func contactsHandler(upstreamURL, projectID string) (*pending.Handler, func(), error) {
	auth, err := identity.New(identity.FromEnv("CONTACTS"))
	if err != nil {
		return nil, nil, err
	}
	if public := os.Getenv("CONTACTS_PUBLIC_URL"); public != "" {
		origin, err := parseOrigin(public)
		if err != nil || origin.Scheme != "https" || origin.Path != "" || strings.Contains(public, "#") {
			return nil, nil, errors.New("CONTACTS_PUBLIC_URL must be an HTTPS origin without a path, query, or fragment")
		}
	}
	if raw := os.Getenv("CONTACTS_DIRECTORY_URL"); raw != "" {
		origin, err := parseOrigin(raw)
		if err != nil || (origin.Scheme != "http" && origin.Scheme != "https") {
			return nil, nil, errors.New("CONTACTS_DIRECTORY_URL must be an HTTP or HTTPS origin")
		}
	}
	reader, err := configureReader(projectID, auth.HTTPClient())
	if err != nil {
		return nil, nil, err
	}
	var extractors []ocr.Extractor
	if reader.extractor != nil {
		extractors = []ocr.Extractor{reader.extractor}
	}
	platform := platformclient.New(upstreamURL, projectID, platformclient.WithHTTPClient(auth.HTTPClient()))
	links := link.NewClient(link.NewResolver(platform, "contacts", os.LookupEnv, map[string]link.Required{"directory": {URLEnv: "CONTACTS_DIRECTORY_URL", PublicURLEnv: "CONTACTS_DIRECTORY_PUBLIC_URL"}}), nil)
	contacts := pending.Serve(api.Unavailable())
	dsn := os.Getenv("CONTACTS_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		contacts.Swap(api.Unavailable())
		return contacts, func() {}, nil
	}
	seed := os.Getenv("CONTACTS_DEV_SEED") == "1"
	stop := pending.Connect("contacts database", storeRetryInitial, func(lifetime context.Context) (io.Closer, error) {
		ctx, cancel := context.WithTimeout(lifetime, storeOpenTimeout)
		defer cancel()
		database, err := store.Open(ctx, dsn)
		if err != nil {
			return nil, err
		}
		if seed {
			if err = database.SeedDev(ctx); err != nil {
				_ = database.Close()
				return nil, err
			}
		}
		worker := ocr.NewWorker(database, extractors, registration.NewRegistrar(database), 1, ocrPerCard)
		var settings registration.Settings
		if err := database.Do(ctx, false, func(tx *store.Tx) error {
			var err error
			settings, err = tx.Settings()
			return err
		}); err != nil {
			_ = database.Close()
			return nil, err
		}
		applySettings := func(s registration.Settings) {
			if reader.model != nil {
				reader.model.Set(s.OCRModel)
				worker.SetPreference(s.ExtractorPreference)
			}
		}
		applySettings(settings)
		workerCtx, stopWorker := context.WithCancel(lifetime)
		done := make(chan struct{})
		go func() { defer close(done); worker.Run(workerCtx) }()
		contacts.Swap(api.New(database, auth, platform, links, api.Options{
			ProjectID: projectID, DirectoryPublicURL: os.Getenv("CONTACTS_DIRECTORY_PUBLIC_URL"),
			OCR: reader.info, OCRQueue: worker, Splitter: reader.splitter,
			OnSettingsChanged: applySettings,
		}))
		return &runningStore{Store: database, cancel: stopWorker, done: done}, nil
	})
	return contacts, stop, nil
}
