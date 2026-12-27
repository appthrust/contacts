package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/appthrust/contacts/cmd/server/internal/ocr"
	"github.com/stretchr/testify/require"
)

func TestReaderBuildIsolation(t *testing.T) {
	original := visionBuild
	t.Cleanup(func() { visionBuild = original })
	visionBuild = ocr.EngineNovaVision
	t.Setenv("CONTACTS_LLM_URL", "https://vision.example.test")
	t.Setenv("OPENAI_BASE_URL", "https://ai-gateway.aigw-pj-test.svc:9443/v1")
	t.Setenv("OPENAI_API_KEY", "test-app")
	t.Setenv("PLATFORM_OIDC_ISSUER", "")
	_, err := configureReader("pj-test", nil)
	require.Error(t, err)
	t.Setenv("PLATFORM_OIDC_ISSUER", "https://issuer.example.test")
	reader, err := configureReader("pj-test", nil)
	require.NoError(t, err)
	require.Equal(t, ocr.EngineNovaVision, reader.extractor.Name())
	require.True(t, reader.info.Available)
	require.Nil(t, reader.info.Probe)
	require.Nil(t, reader.splitter)
	visionBuild = ocr.EngineHaikuVision
	reader, err = configureReader("pj-test", nil)
	require.NoError(t, err)
	require.Equal(t, ocr.EngineHaikuVision, reader.extractor.Name())
	require.Equal(t, ocr.HaikuModel, reader.info.ReleaseModel)
	require.Nil(t, reader.splitter)
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("OPENAI_API_KEY", "")
	reader, err = configureReader("pj-test", nil)
	require.NoError(t, err)
	require.False(t, reader.info.Available)
	require.Equal(t, ocr.EngineHaikuVision, reader.info.Extractor)
	require.Nil(t, reader.extractor)
	require.Nil(t, reader.splitter)
	visionBuild = ocr.EngineJapanHaikuVision
	reader, err = configureReader("pj-test", nil)
	require.NoError(t, err)
	require.False(t, reader.info.Available)
	require.Equal(t, ocr.JapanHaikuModel, reader.info.ReleaseModel)
	require.Nil(t, reader.extractor)
	t.Setenv("OPENAI_BASE_URL", "https://ai-gateway.aigw-pj-test.svc:9443/v1")
	t.Setenv("OPENAI_API_KEY", "test-app")
	t.Setenv("CONTACTS_LLM_MODEL", ocr.HaikuModel)
	reader, err = configureReader("pj-test", nil)
	require.NoError(t, err)
	require.Equal(t, ocr.EngineJapanHaikuVision, reader.extractor.Name())
	require.Equal(t, "jp.anthropic.claude-haiku-5-5", reader.info.ReleaseModel)
	require.Nil(t, reader.splitter)
	require.Nil(t, reader.info.Probe)
	t.Setenv("PLATFORM_OIDC_ISSUER", "")
	_, err = configureReader("pj-test", nil)
	require.Error(t, err)
	t.Setenv("PLATFORM_OIDC_ISSUER", "https://issuer.example.test")
	visionBuild = "invalid"
	_, err = configureReader("pj-test", nil)
	require.Error(t, err)
	visionBuild = ""
	reader, err = configureReader("pj-test", nil)
	require.NoError(t, err)
	require.Equal(t, ocr.EngineGatewayVision, reader.extractor.Name())
	require.NotNil(t, reader.splitter)
}

func TestConfigValidation(t *testing.T) {
	t.Setenv("PLATFORM_OIDC_ISSUER", "")
	t.Setenv("PLATFORM_OIDC_ISSUER_CA_PEM", "")
	staticDir := t.TempDir()
	for _, origin := range []string{"https://dashboard.example.test", "http://127.0.0.1:1", "http://localhost:8080"} {
		_, err := newHandler(staticDir, origin, "pj-test", nil, nil)
		require.NoError(t, err)
	}
	for _, origin := range []string{"http://dashboard.example.test", "https://user:pass@example.test", "https://example.test/path", "https://example.test?q=1", ""} {
		handler, err := newHandler(staticDir, origin, "pj-test", nil, nil)
		require.EqualError(t, err, "PLATFORM_API_URL must be an HTTPS origin (HTTP is allowed only for loopback hosts)")
		require.Nil(t, handler)
	}
	handler, err := newHandler(staticDir, "https://example.test", "BAD", nil, nil)
	require.EqualError(t, err, "PLATFORM_PROJECT_ID must be a non-empty DNS label (at most 63 lowercase alphanumeric or hyphen characters, starting and ending with alphanumeric)")
	require.Nil(t, handler)
	for _, origin := range []string{"http://example.test", "https://example.test/", "https://example.test/#"} {
		t.Setenv("CONTACTS_PUBLIC_URL", origin)
		_, _, err := contactsHandler("http://127.0.0.1:1", "pj-test")
		require.Error(t, err)
	}
	t.Setenv("CONTACTS_PUBLIC_URL", "")
	for _, origin := range []string{"ftp://example.test", "http://example.test/path", "https://user:pass@example.test"} {
		t.Setenv("CONTACTS_DIRECTORY_URL", origin)
		_, _, err := contactsHandler("http://127.0.0.1:1", "pj-test")
		require.Error(t, err)
	}
}

func TestHandlersRejectInvalidIdentityCA(t *testing.T) {
	t.Setenv("PLATFORM_OIDC_ISSUER", "https://issuer.example.test")
	t.Setenv("PLATFORM_OIDC_ISSUER_CA_PEM", "invalid PEM")
	contacts, cleanup, err := contactsHandler("https://platform.example.test", "pj-test")
	require.EqualError(t, err, "OIDC CA PEM must contain only PEM certificates")
	require.Nil(t, contacts)
	require.Nil(t, cleanup)
	handler, err := newHandler(t.TempDir(), "https://platform.example.test", "pj-test", nil, nil)
	require.EqualError(t, err, "OIDC CA PEM must contain only PEM certificates")
	require.Nil(t, handler)
}

func TestPendingSurfaceAndRelease(t *testing.T) {
	for _, key := range []string{"CONTACTS_DATABASE_URL", "DATABASE_URL", "CONTACTS_PUBLIC_URL", "CONTACTS_DIRECTORY_URL", "PLATFORM_OIDC_ISSUER", "PLATFORM_OIDC_ISSUER_CA_PEM"} {
		t.Setenv(key, "")
	}
	t.Setenv("CONTACTS_DIRECTORY_PUBLIC_URL", "https://directory.example.test")
	for key, value := range map[string]string{"CONTACTS_RELEASE_VERSION": "release", "CONTACTS_SOURCE_REVISION": "", "CONTACTS_ARTIFACT_DIGEST": "digest"} {
		t.Setenv(key, value)
	}
	contacts, cleanup, err := contactsHandler("http://127.0.0.1:1", "pj-test")
	require.NoError(t, err)
	defer cleanup()
	handler, err := newHandler(t.TempDir(), "http://127.0.0.1:1", "pj-test", contacts, contacts.Ready)
	require.NoError(t, err)
	for path, status := range map[string]int{"/healthz": 200, "/readyz": 200, "/api/contacts/v1/me": 503, "/api/contacts/v1/settings": 503, "/api/contacts/v1/sheets/sheet/image": 503, "/releasez": 200, "/api/unknown": 404} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, status, w.Code, path)
		if path == "/releasez" {
			require.JSONEq(t, `{"releaseVersion":"release","artifactDigest":"digest"}`, w.Body.String())
		}
	}
	for method, path := range map[string]string{http.MethodPut: "/api/contacts/v1/settings", http.MethodPost: "/api/contacts/v1/cards/card/unlink"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		require.Equal(t, 503, w.Code, path)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/config", nil))
	var config map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &config))
	require.Equal(t, map[string]string{"projectId": "pj-test", "publicUrl": "", "directoryUrl": "https://directory.example.test"}, config)
	t.Setenv("CONTACTS_DATABASE_URL", "postgres://postgres@127.0.0.1:1/contacts?sslmode=disable&connect_timeout=1")
	pending, stop, err := contactsHandler("http://127.0.0.1:1", "pj-test")
	require.NoError(t, err)
	defer stop()
	handler, err = newHandler(t.TempDir(), "http://127.0.0.1:1", "pj-test", pending, pending.Ready)
	require.NoError(t, err)
	for path, status := range map[string]int{"/healthz": 200, "/readyz": 503, "/api/contacts/v1/me": 503, "/api/contacts/v1/settings": 503, "/api/contacts/v1/sheets/sheet/image": 503} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, status, w.Code, path)
	}
}

func TestReleaseFallbackRequestLog(t *testing.T) {
	for _, key := range []string{"PLATFORM_OIDC_ISSUER", "PLATFORM_OIDC_ISSUER_CA_PEM", "CONTACTS_RELEASE_VERSION", "CONTACTS_SOURCE_REVISION", "CONTACTS_ARTIFACT_DIGEST"} {
		t.Setenv(key, "")
	}
	handler, err := newHandler(t.TempDir(), "http://127.0.0.1:1", "pj-test", nil, nil)
	require.NoError(t, err)
	var logs bytes.Buffer
	server := newServer(":8080", handler, &logs)
	w := httptest.NewRecorder()
	server.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/releasez?private=query-marker", nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, "UI release status unavailable\n", w.Body.String())

	var entry struct {
		Msg, Service, Path, Outcome, Reason string
		Status                              int
	}
	require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
	require.Equal(t, 1, bytes.Count(logs.Bytes(), []byte("\n")))
	require.NotContains(t, logs.String(), "query-marker")
	require.Equal(t, "request", entry.Msg)
	require.Equal(t, "contacts", entry.Service)
	require.Equal(t, "/releasez", entry.Path)
	require.Equal(t, http.StatusServiceUnavailable, entry.Status)
	require.Equal(t, "unavailable", entry.Outcome)
	require.Equal(t, "release_status_unavailable", entry.Reason)
}
