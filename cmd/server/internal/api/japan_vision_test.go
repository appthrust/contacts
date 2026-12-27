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

	"github.com/appthrust/appserver-go/appserver/httpx"
	"github.com/appthrust/contacts/cmd/server/internal/domain"
	"github.com/appthrust/contacts/cmd/server/internal/ocr"
	"github.com/appthrust/contacts/cmd/server/internal/registration"
	"github.com/stretchr/testify/require"
)

const japanImageHeader = "X-Contacts-Japan-Image"

func TestJapanVisionConsentBoundary(t *testing.T) {
	h := newHarness(t, nil)
	a := h.handler.(*API)
	a.options.OCR = OCRInfo{Extractor: ocr.EngineJapanHaikuVision, ReleaseModel: ocr.JapanHaikuModel}
	const fictional = "X-Contacts-Fictional-Image"
	const engine = ocr.EngineJapanHaikuVision
	for _, tc := range []struct {
		engine string
		header http.Header
	}{
		{engine, http.Header{}},
		{engine, http.Header{fictional: {ocr.EngineHaikuVision}}},
		{engine, http.Header{japanImageHeader: {ocr.EngineHaikuVision}}},
		{engine, http.Header{japanImageHeader: {engine, "manual"}}},
		{engine, http.Header{japanImageHeader: {engine}, fictional: {ocr.EngineHaikuVision}}},
		{ocr.EngineHaikuVision, http.Header{japanImageHeader: {engine}, fictional: {ocr.EngineHaikuVision}}},
		{ocr.EngineNovaVision, http.Header{japanImageHeader: {engine}}},
		{ocr.EngineGatewayVision, http.Header{japanImageHeader: {"manual"}}},
	} {
		a.options.OCR.Extractor = tc.engine
		for _, path := range []string{"/cards", "/cards/missing/ocr"} {
			r := httptest.NewRequest(http.MethodPost, "/api/contacts/v1"+path, nil)
			r.Header = tc.header.Clone()
			r.Header.Set("Authorization", token("owner"))
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			require.Equal(t, 400, w.Code, "%s %s: %s", tc.engine, path, w.Body.String())
			require.NotContains(t, w.Body.String(), "multipart", "consent precedes file processing")
		}
	}
	a.options.OCR.Extractor = engine
	auth, sign := assertionIdentity(t)
	access := New(h.db, auth, nil, nil, Options{ProjectID: "pj-test", OCR: a.options.OCR})
	for _, path := range []string{"/cards", "/cards/missing/ocr", "/cards/missing/confirm"} {
		r := httptest.NewRequest(http.MethodPost, "/api/contacts/v1"+path, nil)
		r.Header.Set("Authorization", sign("pj-test", "contacts:write"))
		r.Header.Set(japanImageHeader, engine)
		w := httptest.NewRecorder()
		access.ServeHTTP(w, r)
		require.Equal(t, 403, w.Code, w.Body.String())
	}
}

func TestJapanVisionRegistrationJourney(t *testing.T) {
	const base = "https://ai-gateway.aigw-pj-test.svc:9443/v1"
	const engine = ocr.EngineJapanHaikuVision
	const answer = `{"company":"株式会社架空星図","department":"試作開発部","title":"主任","name":"見本 太郎","email":"taro.mihon@example.test"}`
	var calls atomic.Int32
	extractor, err := ocr.NewVisionExtractor(engine, "pj-test", base, "test-app", probeTransport(func(r *http.Request) (*http.Response, error) {
		data, err := io.ReadAll(r.Body)
		if err != nil || r.URL.String() != base+"/responses" || r.Header.Get("Authorization") != "Bearer test-app" ||
			!strings.Contains(string(data), `"model":"jp.anthropic.claude-haiku-5-5"`) || !strings.Contains(string(data), `"store":false`) ||
			!strings.Contains(string(data), `"image_url":"data:image/jpeg;base64,`) || strings.Contains(string(data), "fictional") ||
			strings.Contains(string(data), token("owner")) || strings.Contains(string(data), "exchangedAt") {
			return nil, fmt.Errorf("unexpected provider request")
		}
		w := httptest.NewRecorder()
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(503) // Gateway cannot verify retention.
		case 2:
			w.WriteHeader(403) // The selected model was withdrawn.
		default:
			text, _ := json.Marshal("```json\n" + answer + "\n```")
			fmt.Fprintf(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":%s}]}]}`, text)
		}
		return w.Result(), nil
	}))
	require.NoError(t, err)
	h := newHarness(t, extractor)
	a := h.handler.(*API)
	a.options.OCR = OCRInfo{Available: true, Extractor: engine, ReleaseModel: ocr.JapanHaikuModel}
	me := call[meResponse](h, "owner", "GET", "/me", nil, 200)
	require.Equal(t, ocr.JapanHaikuModel, me.OCR.Model)
	require.True(t, me.OCR.Available)
	settings := call[registration.Settings](h, "admin", "GET", "/settings", nil, 200)
	require.Equal(t, registration.ModeReview, settings.Mode)
	settings.Mode = registration.ModeAuto
	call[httpx.Error](h, "admin", "PUT", "/settings", settings, 400)
	settings.Mode = registration.ModeOff
	call[registration.Settings](h, "admin", "PUT", "/settings", settings, 200)
	require.False(t, call[meResponse](h, "owner", "GET", "/me", nil, 200).OCR.Available)
	consent := "manual"
	h.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if consent != "" {
			r.Header.Set(japanImageHeader, consent)
		}
		a.ServeHTTP(w, r)
	})
	manual := h.upload("owner", "")
	require.Equal(t, "unavailable", manual.OCRState)
	retry := "/cards/" + manual.ID + "/ocr"
	call[httpx.Error](h, "owner", "POST", retry, nil, 400)
	consent = engine
	call[httpx.Error](h, "owner", "POST", retry, nil, 409)
	call[httpx.Error](h, "owner", "POST", "/cards", nil, 409)
	settings.Mode = registration.ModeReview
	call[registration.Settings](h, "admin", "PUT", "/settings", settings, 200)
	consent = "manual"
	stored := h.upload("owner", "")
	require.Equal(t, "unavailable", stored.OCRState)
	pending, err := h.db.ClaimPendingCards(t.Context(), 1, time.Minute)
	require.NoError(t, err)
	require.Empty(t, pending, "a storage-only upload cannot become a read after settings change")
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); h.worker.Run(ctx) }()
	t.Cleanup(func() { stop(); <-done })
	consent = engine
	card := h.upload("owner", "")
	path := "/cards/" + card.ID
	for i, want := range []string{"Unavailable", "Unavailable", "NeedsReview"} {
		if i > 0 {
			consent = ""
			call[httpx.Error](h, "owner", "POST", path+"/ocr", nil, 400)
			require.EqualValues(t, i, calls.Load())
			consent = engine
			call[domain.BusinessCard](h, "owner", "POST", path+"/ocr", nil, 202)
		}
		require.Eventually(t, func() bool {
			card = call[domain.BusinessCard](h, "owner", "GET", path, nil, 200)
			return card.Decision != nil
		}, 4*time.Second, 10*time.Millisecond)
		require.Equal(t, &want, card.Decision)
		require.Nil(t, card.ContactID)
		require.EqualValues(t, i+1, calls.Load())
	}
	require.Equal(t, ocr.JapanHaikuModel, card.Extraction.Model)
	require.Equal(t, "試作開発部", card.Extraction.Fields.Department)
	consent = ""
	contact := call[domain.Contact](h, "owner", "POST", path+"/confirm", map[string]any{"contact": map[string]any{"fullName": card.Extraction.Fields.FullName, "emails": card.Extraction.Fields.Emails, "visibility": "private"}}, 200)
	saved := call[domain.Contact](h, "owner", "GET", "/contacts/"+contact.ID, nil, 200)
	require.Equal(t, "member", saved.RegisteredBy)
	require.Equal(t, "見本 太郎", saved.FullName)
	require.Equal(t, []string{"taro.mihon@example.test"}, saved.Emails)
	require.EqualValues(t, 3, calls.Load())
}
