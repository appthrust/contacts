package appname

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/appthrust/appserver-go/appserver/identity"
	"github.com/appthrust/appserver-go/appserver/platformclient"
	"github.com/stretchr/testify/require"
)

type stubPlatform struct {
	installations []platformclient.AppInstallation
	stacks        []platformclient.ApplicationStack
	err           error
	calls         int
}

func (s *stubPlatform) AppInstallations(context.Context, string) ([]platformclient.AppInstallation, error) {
	s.calls++
	return s.installations, s.err
}

func (s *stubPlatform) ApplicationStacks(context.Context, string) ([]platformclient.ApplicationStack, error) {
	return s.stacks, s.err
}

func applicationServer(t *testing.T, status int, body any) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/projects/pj-test/applications/contacts-app", r.URL.Path)
		require.Equal(t, "Bearer viewer", r.Header.Get("Authorization"))
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(server.Close)
	return server
}

func installed() *stubPlatform {
	return &stubPlatform{
		installations: []platformclient.AppInstallation{{DefinitionID: "directory", StackID: "directory"}, {DefinitionID: "contacts", StackID: "contacts-stack"}},
		stacks:        []platformclient.ApplicationStack{{ID: "directory", ApplicationID: "directory"}, {ID: "contacts-stack", ApplicationID: "contacts-app"}},
	}
}

func TestLoadFollowsInstallationStackApplication(t *testing.T) {
	server := applicationServer(t, http.StatusOK, map[string]string{"id": "contacts-app", "displayName": " 名刺・連絡先 "})
	platform := installed()
	resolver := NewResolver(platform, server.URL, "pj-test", server.Client(), "contacts")

	app, err := resolver.Load(context.Background(), "member-1", "Bearer viewer")
	require.NoError(t, err)
	require.Equal(t, Application{ID: "contacts-app", DisplayName: "名刺・連絡先"}, app)

	// Cached per subject until the TTL passes.
	_, err = resolver.Load(context.Background(), "member-1", "Bearer viewer")
	require.NoError(t, err)
	require.Equal(t, 1, platform.calls)
	now := time.Now()
	resolver.now = func() time.Time { return now.Add(cacheTTL + time.Second) }
	_, err = resolver.Load(context.Background(), "member-1", "Bearer viewer")
	require.NoError(t, err)
	require.Equal(t, 2, platform.calls)
}

func TestLoadWithoutInstallationOrStack(t *testing.T) {
	server := applicationServer(t, http.StatusOK, map[string]string{})
	platform := installed()
	platform.installations = platform.installations[:1]
	_, err := NewResolver(platform, server.URL, "pj-test", server.Client(), "contacts").Load(context.Background(), "m", "Bearer viewer")
	require.ErrorIs(t, err, errNotInstalled)

	platform = installed()
	platform.stacks = platform.stacks[:1]
	_, err = NewResolver(platform, server.URL, "pj-test", server.Client(), "contacts").Load(context.Background(), "m", "Bearer viewer")
	require.ErrorIs(t, err, errNotInstalled)
}

func authenticateAs(kind string) AuthenticateFunc {
	return func(context.Context, string) (identity.Identity, string, error) {
		var claims identity.Identity
		claims.Principal.Kind = kind
		claims.Principal.Subject = "member-1"
		return claims, "Bearer viewer", nil
	}
}

func get(t *testing.T, handler http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/application", nil)
	request.Header.Set("Authorization", "Bearer viewer")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestHandler(t *testing.T) {
	server := applicationServer(t, http.StatusOK, map[string]string{"id": "contacts-app", "displayName": "名刺・連絡先"})
	resolver := NewResolver(installed(), server.URL, "pj-test", server.Client(), "contacts")

	recorder := get(t, NewHandler(resolver, authenticateAs("user")))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.JSONEq(t, `{"id":"contacts-app","displayName":"名刺・連絡先"}`, recorder.Body.String())

	require.Equal(t, http.StatusForbidden, get(t, NewHandler(resolver, authenticateAs("key"))).Code)

	unauthenticated := httptest.NewRecorder()
	NewHandler(resolver, authenticateAs("user")).ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, "/application", nil))
	require.Equal(t, http.StatusUnauthorized, unauthenticated.Code)
}

func TestHandlerMapsPlatformFailures(t *testing.T) {
	for status, want := range map[int]int{http.StatusForbidden: http.StatusForbidden, http.StatusNotFound: http.StatusNotFound, http.StatusInternalServerError: http.StatusServiceUnavailable} {
		server := applicationServer(t, status, map[string]string{})
		resolver := NewResolver(installed(), server.URL, "pj-test", server.Client(), "contacts")
		require.Equal(t, want, get(t, NewHandler(resolver, authenticateAs("user"))).Code, "platform status %d", status)
	}
}
