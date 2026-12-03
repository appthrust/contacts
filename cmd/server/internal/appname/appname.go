// Package appname serves GET /application: this installation's display name,
// read from the Platform API so the header and the browser tab show the same
// name as the Dashboard (Application.displayName). The chain is
// app installation (definition "contacts") → its ApplicationStack → its
// Application, each read as the signed-in member.
package appname

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/appthrust/appserver-go/appserver/httpx"
	"github.com/appthrust/appserver-go/appserver/identity"
	"github.com/appthrust/appserver-go/appserver/platformclient"
)

const cacheTTL = 60 * time.Second

// Application is the response body. DisplayName is empty when the Application
// has none; the UI then keeps its own product name.
type Application struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
}

type platform interface {
	AppInstallations(ctx context.Context, bearer string) ([]platformclient.AppInstallation, error)
	ApplicationStacks(ctx context.Context, bearer string) ([]platformclient.ApplicationStack, error)
}

type cached struct {
	app     Application
	expires time.Time
}

// Resolver finds the Application behind this app's installation and caches it per subject.
type Resolver struct {
	platform  platform
	origin    string
	projectID string
	http      *http.Client
	self      string
	now       func() time.Time
	mu        sync.Mutex
	cache     map[string]cached
}

// NewResolver reads through client for the installation and stack lists and
// GETs the Application from origin with httpClient.
func NewResolver(client platform, origin, projectID string, httpClient *http.Client, self string) *Resolver {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Resolver{platform: client, origin: strings.TrimRight(origin, "/"), projectID: projectID, http: httpClient, self: self, now: time.Now, cache: map[string]cached{}}
}

// errNotInstalled means no installation or stack names this app's Application.
var errNotInstalled = errors.New("application not found for this installation")

// Load returns the Application of the installation whose definition is self.
func (r *Resolver) Load(ctx context.Context, subject, bearer string) (Application, error) {
	r.mu.Lock()
	if hit, ok := r.cache[subject]; ok && r.now().Before(hit.expires) {
		r.mu.Unlock()
		return hit.app, nil
	}
	r.mu.Unlock()

	installations, err := r.platform.AppInstallations(ctx, bearer)
	if err != nil {
		return Application{}, err
	}
	stackID := ""
	for _, installation := range installations {
		if installation.DefinitionID == r.self {
			stackID = installation.StackID
			break
		}
	}
	if stackID == "" {
		return Application{}, errNotInstalled
	}
	stacks, err := r.platform.ApplicationStacks(ctx, bearer)
	if err != nil {
		return Application{}, err
	}
	applicationID := ""
	for _, stack := range stacks {
		if stack.ID == stackID {
			applicationID = stack.ApplicationID
			break
		}
	}
	if applicationID == "" {
		return Application{}, errNotInstalled
	}
	app, err := r.application(ctx, bearer, applicationID)
	if err != nil {
		return Application{}, err
	}
	r.mu.Lock()
	r.cache[subject] = cached{app: app, expires: r.now().Add(cacheTTL)}
	r.mu.Unlock()
	return app, nil
}

func (r *Resolver) application(ctx context.Context, bearer, applicationID string) (Application, error) {
	path := "/api/v1/projects/" + url.PathEscape(r.projectID) + "/applications/" + url.PathEscape(applicationID)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, r.origin+path, nil)
	if err != nil {
		return Application{}, err
	}
	request.Header.Set("Authorization", bearer)
	request.Header.Set("Accept", "application/json")
	response, err := r.http.Do(request)
	if err != nil {
		return Application{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Application{}, &platformclient.HTTPError{Path: path, StatusCode: response.StatusCode}
	}
	var body struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&body); err != nil {
		return Application{}, fmt.Errorf("decode application: %w", err)
	}
	if body.ID == "" {
		body.ID = applicationID
	}
	return Application{ID: body.ID, DisplayName: strings.TrimSpace(body.DisplayName)}, nil
}

// AuthenticateFunc matches identity.Authenticator.Authenticate.
type AuthenticateFunc func(ctx context.Context, header string) (identity.Identity, string, error)

// NewHandler serves GET /application for signed-in members (not access keys).
func NewHandler(resolver *Resolver, authenticate AuthenticateFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			httpx.WriteError(w, httpx.Fail(http.StatusMethodNotAllowed, "method_not_allowed", "Only GET is supported"), "application")
			return
		}
		header := r.Header.Get("Authorization")
		if header == "" {
			httpx.WriteError(w, httpx.Fail(http.StatusUnauthorized, "unauthenticated", "A bearer token is required"), "application")
			return
		}
		claims, bearer, err := authenticate(r.Context(), header)
		if err != nil {
			identity.WriteError(w, err)
			return
		}
		if claims.Principal.Kind == "key" {
			httpx.WriteError(w, httpx.Fail(http.StatusForbidden, "key_not_permitted", "Access keys cannot read the application name"), "application")
			return
		}
		app, err := resolver.Load(r.Context(), claims.Principal.Subject, bearer)
		if err != nil {
			var status *platformclient.HTTPError
			switch {
			case errors.As(err, &status) && (status.StatusCode == http.StatusUnauthorized || status.StatusCode == http.StatusForbidden):
				httpx.WriteError(w, httpx.Fail(http.StatusForbidden, "forbidden", "You do not have permission to read this application"), "application")
			case errors.Is(err, errNotInstalled) || (errors.As(err, &status) && status.StatusCode == http.StatusNotFound):
				httpx.WriteError(w, httpx.NotFound(), "application")
			default:
				httpx.WriteError(w, httpx.Fail(http.StatusServiceUnavailable, "application_unavailable", "The application name is unavailable"), "application")
			}
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpx.WriteJSON(w, http.StatusOK, app)
	})
}
