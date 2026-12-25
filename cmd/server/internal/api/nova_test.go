package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/appthrust/contacts/cmd/server/internal/domain"
	"github.com/appthrust/contacts/cmd/server/internal/ocr"
	"github.com/appthrust/contacts/cmd/server/internal/registration"
	"github.com/stretchr/testify/require"
)

func TestVisionRegistrationJourney(t *testing.T) {
	for _, pair := range []struct{ engine, model string }{{ocr.EngineNovaVision, ocr.NovaModel}, {ocr.EngineHaikuVision, ocr.HaikuModel}} {
		t.Run(pair.engine, func(t *testing.T) { visionRegistrationJourney(t, pair.engine, pair.model) })
	}
}

func visionRegistrationJourney(t *testing.T, engine, model string) {
	const gateway = "https://ai-gateway.aigw-pj-test.svc:9443/v1"
	const english = `{"count":1,"fullName":"Aoi Sample","company":"Fictional Works","emails":["aoi@fictional.test"],"confidence":0.99,"fieldConfidence":{"fullName":0.99,"company":0.98,"emails":0.97}}`
	var calls atomic.Int32
	extractor, err := ocr.NewVisionExtractor(engine, "pj-test", gateway, "test-app", probeTransport(func(r *http.Request) (*http.Response, error) {
		raw, err := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), `"model":"`+model+`"`) {
			return nil, fmt.Errorf("wrong model")
		}
		if err != nil || r.URL.String() != gateway+"/responses" || r.Header.Get("Authorization") != "Bearer test-app" || !strings.Contains(string(raw), `"image_url":"data:image/jpeg;base64,`) {
			return nil, fmt.Errorf("unexpected Vision request")
		}
		answer := english
		switch calls.Add(1) {
		case 1:
			answer = "```json\n" + `{"name":"見本太郎","company":"株式会社架空星図","department":"設計開発部","title":"主任","email":"taro.mihon@example.test"}` + "\n```"
		case 4:
			answer = strings.Replace(english, "0.97", "0.23", 1)
		}
		w := httptest.NewRecorder()
		text, _ := json.Marshal(answer)
		fmt.Fprintf(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":%s}]}]}`, text)
		return w.Result(), nil
	}))
	require.NoError(t, err)
	h := newHarness(t, extractor)
	a := h.handler.(*API)
	a.options.OCR = OCRInfo{Extractor: engine, ReleaseModel: model, Available: true}
	require.Equal(t, model, call[meResponse](h, "owner", "GET", "/me", nil, 200).OCR.Model)
	oldConsent := httptest.NewRequest("POST", "/api/contacts/v1/cards/missing/ocr", nil)
	oldConsent.Header.Set("Authorization", token("owner"))
	other := ocr.EngineHaikuVision
	if engine == other {
		other = ocr.EngineNovaVision
	}
	oldConsent.Header.Set("X-Contacts-Fictional-Image", other)
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, oldConsent)
	require.Equal(t, 400, rec.Code)
	h.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			r.Header.Set("X-Contacts-Fictional-Image", engine)
		}
		a.ServeHTTP(w, r)
	})
	// Disable reading after upload but before the worker starts. The
	// original handoff is valid; the new policy must still prevent sending.
	queued := h.upload("owner", "")
	settings := call[registration.Settings](h, "admin", "GET", "/settings", nil, 200)
	settings.Mode = registration.ModeOff
	call[registration.Settings](h, "admin", "PUT", "/settings", settings, 200)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); h.worker.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	check := func(card domain.BusinessCard, want string) domain.BusinessCard {
		t.Helper()
		require.Eventually(t, func() bool {
			card = call[domain.BusinessCard](h, "owner", "GET", "/cards/"+card.ID, nil, 200)
			return card.Decision != nil || card.OCRState == "failed"
		}, 4*time.Second, 10*time.Millisecond)
		require.Equal(t, &want, card.Decision)
		return card
	}
	check(queued, "Unavailable")
	require.Zero(t, calls.Load())
	settings.Mode = registration.ModeReview
	call[registration.Settings](h, "admin", "PUT", "/settings", settings, 200)
	first := check(h.upload("owner", ""), "NeedsReview")
	require.Nil(t, first.ContactID)
	require.Equal(t, "設計開発部", first.Extraction.Fields.Department)
	require.Equal(t, model, first.Extraction.Model)
	require.Equal(t, engine, first.Extraction.Engine)
	corrected := call[domain.Contact](h, "owner", "POST", "/cards/"+first.ID+"/confirm", map[string]any{"contact": map[string]any{"fullName": "見本 太郎", "department": "試作開発部", "emails": first.Extraction.Fields.Emails}, "companyName": first.Extraction.Fields.Company}, 200)
	saved := call[domain.Contact](h, "owner", "GET", "/contacts/"+corrected.ID, nil, 200)
	require.Equal(t, "見本 太郎", saved.FullName)
	require.Equal(t, "試作開発部", *saved.Department)
	require.Equal(t, "member", saved.RegisteredBy)
	require.Equal(t, "設計開発部", saved.Cards[0].Extraction.Fields.Department)
	settings.Mode = registration.ModeAuto
	call[registration.Settings](h, "admin", "PUT", "/settings", settings, 200)
	created := check(h.upload("owner", ""), "AutoCreated")
	auto := call[domain.Contact](h, "owner", "GET", "/contacts/"+*created.ContactID, nil, 200)
	require.Equal(t, "Aoi Sample", auto.FullName)
	require.Equal(t, "auto", auto.RegisteredBy)
	linked := check(h.upload("owner", ""), "AutoLinked")
	require.Equal(t, created.ContactID, linked.ContactID)
	unsure := check(h.upload("owner", ""), "NeedsReview")
	require.Nil(t, unsure.ContactID)
	require.Equal(t, "low_confidence", *unsure.DecisionReason)
	settings.Mode = registration.ModeOff
	call[registration.Settings](h, "admin", "PUT", "/settings", settings, 200)
	check(h.upload("owner", ""), "Unavailable")
	settings.Mode = registration.ModeReview
	call[registration.Settings](h, "admin", "PUT", "/settings", settings, 200)
	a.options.OCR.Available = false
	manual := check(h.upload("owner", ""), "Unavailable")
	require.Equal(t, int32(4), calls.Load())
	a.options.OCR.Available = true
	retry := call[domain.BusinessCard](h, "owner", "POST", "/cards/"+manual.ID+"/ocr", nil, 202)
	check(retry, "NeedsReview")
	require.Equal(t, int32(5), calls.Load())
}
