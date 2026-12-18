package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const testManagementKey = "123456789012"

type fakeServer struct {
	t      *testing.T
	server *httptest.Server

	mu sync.Mutex

	key        string
	token      string
	loginCount int
	expireNext bool

	healthStatus int

	currentProfileID    string
	profiles            []map[string]any
	subscriptions       []subscriptionView
	operations          []string
	sawAllProfilesQuery bool
	profileQueries      []string
	selected            string
	selectPath          string
	selectFailCode      string
	createCalls         int
	updateCalls         int
	lastCreateBody      string
	lastUpdateBody      string
	lastUpdateMethod    string

	updateBusyRemaining int
	updateDelay         time.Duration
	updateNodes         int

	putCalls int

	healthVersion string

	coreRunning         bool
	coreType            string
	runtimeState        string
	currentProfileName  string
	runningProfileID    string
	runningProfileName  string
	webVersion          string
	configuredProxyPort int
	runningProxyPort    int
	listeners           []Listener

	routingProfiles  []routingProfileView
	routingRules     map[string][]RoutingRule
	routingTemplates []routingTemplate
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	f := &fakeServer{
		t:            t,
		key:          testManagementKey,
		token:        "session-token",
		healthStatus: http.StatusOK,
		updateDelay:  10 * time.Millisecond,
		updateNodes:  1,
		runtimeState: "running",
		webVersion:   "8.0.6",
		routingRules: map[string][]RoutingRule{},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeServer) writeEnvelope(w http.ResponseWriter, status int, success bool, code, messageKey string, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success":    success,
		"code":       code,
		"messageKey": messageKey,
		"data":       data,
	})
}

func (f *fakeServer) writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (f *fakeServer) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/health" {
		f.mu.Lock()
		status := f.healthStatus
		version := f.healthVersion
		f.mu.Unlock()
		if status != http.StatusOK {
			f.writeEnvelope(w, status, false, "unhealthy", "errors.internal", nil)
			return
		}
		if version != "" {
			w.Header().Set("X-v2rayn-WebAPI-version", version)
		}
		f.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	if r.URL.Path == "/api/auth/login" && r.Method == http.MethodPost {
		f.handleLogin(w, r)
		return
	}

	if !f.authenticate(w, r) {
		return
	}

	switch {
	case r.URL.Path == "/api/status" && r.Method == http.MethodGet:
		f.mu.Lock()
		status := Status{
			CoreRunning:         f.coreRunning,
			CoreType:            f.coreType,
			RuntimeState:        f.runtimeState,
			CurrentProfileID:    f.currentProfileID,
			CurrentProfileName:  f.currentProfileName,
			RunningProfileID:    f.runningProfileID,
			RunningProfileName:  f.runningProfileName,
			WebVersion:          f.webVersion,
			ConfiguredProxyPort: f.configuredProxyPort,
			RunningProxyPort:    f.runningProxyPort,
			Listeners:           append([]Listener(nil), f.listeners...),
		}
		f.mu.Unlock()
		f.writeEnvelope(w, http.StatusOK, true, "ok", "status.loaded", status)
	case r.URL.Path == "/api/profiles" && r.Method == http.MethodGet:
		f.handleProfiles(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/profiles/") && strings.HasSuffix(r.URL.Path, "/select"):
		f.handleSelect(w, r)
	case r.URL.Path == "/api/subscriptions" && r.Method == http.MethodGet:
		f.mu.Lock()
		items := append([]subscriptionView(nil), f.subscriptions...)
		f.mu.Unlock()
		f.writeEnvelope(w, http.StatusOK, true, "ok", "subscriptions.loaded", items)
	case r.URL.Path == "/api/subscriptions" && r.Method == http.MethodPost:
		f.handleCreateSubscription(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/subscriptions/") && strings.HasSuffix(r.URL.Path, "/update"):
		f.handleSubscriptionUpdate(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/subscriptions/") && r.Method == http.MethodPut:
		f.handleUpdateSubscription(w, r)
	case r.URL.Path == "/api/operations" && r.Method == http.MethodGet:
		f.mu.Lock()
		operations := append([]string(nil), f.operations...)
		f.mu.Unlock()
		f.writeEnvelope(w, http.StatusOK, true, "ok", "operations.loaded", operations)
	case r.URL.Path == "/api/settings/routing-profiles" && r.Method == http.MethodGet:
		f.mu.Lock()
		profiles := append([]routingProfileView(nil), f.routingProfiles...)
		f.mu.Unlock()
		f.writeEnvelope(w, http.StatusOK, true, "ok", "routing.profilesLoaded", profiles)
	case r.URL.Path == "/api/settings/core-templates" && r.Method == http.MethodGet:
		f.mu.Lock()
		templates := append([]routingTemplate(nil), f.routingTemplates...)
		f.mu.Unlock()
		f.writeEnvelope(w, http.StatusOK, true, "ok", "coreTemplates.loaded", templates)
	case strings.HasPrefix(r.URL.Path, "/api/settings/routing-profiles/") &&
		strings.HasSuffix(r.URL.Path, "/rules") && r.Method == http.MethodGet:
		f.handleRoutingRules(w, r)
	default:
		f.writeEnvelope(w, http.StatusNotFound, false, "route_not_found", "errors.routeNotFound", nil)
	}
}

func (f *fakeServer) handleLogin(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Key string `json:"key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		f.writeEnvelope(w, http.StatusBadRequest, false, "json_invalid", "errors.invalidInput", nil)
		return
	}

	f.mu.Lock()
	f.loginCount++
	valid := request.Key == f.key
	token := f.token
	f.mu.Unlock()

	if !valid {
		f.writeEnvelope(w, http.StatusUnauthorized, false, "management_key_invalid", "errors.unauthorized", nil)
		return
	}
	f.writeEnvelope(w, http.StatusOK, true, "", "", map[string]any{
		"token":     token,
		"expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
}

func (f *fakeServer) authenticate(w http.ResponseWriter, r *http.Request) bool {
	f.mu.Lock()
	if f.expireNext {
		f.expireNext = false
		f.mu.Unlock()
		f.writeEnvelope(w, http.StatusUnauthorized, false, "unauthorized", "errors.unauthorized", nil)
		return false
	}
	token := f.token
	f.mu.Unlock()

	if r.Header.Get("Authorization") != "Bearer "+token {
		f.writeEnvelope(w, http.StatusUnauthorized, false, "unauthorized", "errors.unauthorized", nil)
		return false
	}
	return true
}

func (f *fakeServer) handleProfiles(w http.ResponseWriter, r *http.Request) {
	values, present := r.URL.Query()["subscriptionId"]
	subscriptionID := ""
	all := true
	if present && len(values) > 0 {
		subscriptionID = values[0]
		all = subscriptionID == ""
	}

	f.mu.Lock()
	f.profileQueries = append(f.profileQueries, subscriptionID)
	if present && all {
		f.sawAllProfilesQuery = true
	}
	profiles := make([]map[string]any, 0, len(f.profiles))
	for _, profile := range f.profiles {
		if all || profile["subscriptionId"] == subscriptionID {
			profiles = append(profiles, profile)
		}
	}
	f.mu.Unlock()

	f.writeEnvelope(w, http.StatusOK, true, "ok", "profiles.loaded", profiles)
}

func (f *fakeServer) handleSelect(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/profiles/"), "/select")

	f.mu.Lock()
	f.selected = id
	f.selectPath = r.URL.EscapedPath()
	failure := f.selectFailCode
	f.mu.Unlock()

	if failure != "" {
		f.writeEnvelope(w, http.StatusConflict, false, failure, "profiles.notFound", nil)
		return
	}
	f.writeEnvelope(w, http.StatusOK, true, "ok", "core.started", map[string]any{"profileId": id})
}

func (f *fakeServer) handleCreateSubscription(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var payload struct {
		Remarks            string `json:"remarks"`
		URL                string `json:"url"`
		Enabled            bool   `json:"enabled"`
		Type               string `json:"type"`
		AutoUpdateInterval int    `json:"autoUpdateInterval"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		f.writeEnvelope(w, http.StatusBadRequest, false, "json_invalid", "errors.invalidInput", nil)
		return
	}

	f.mu.Lock()
	f.createCalls++
	f.lastCreateBody = string(body)
	item := subscriptionView{
		ID:                 "sub-" + strconv.Itoa(f.createCalls),
		Remarks:            payload.Remarks,
		URL:                payload.URL,
		Enabled:            payload.Enabled,
		Type:               payload.Type,
		AutoUpdateInterval: payload.AutoUpdateInterval,
	}
	f.subscriptions = append(f.subscriptions, item)
	f.mu.Unlock()

	f.writeEnvelope(w, http.StatusCreated, true, "ok", "subscriptions.added", item)
}

func (f *fakeServer) handleUpdateSubscription(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/subscriptions/"), "")

	body, _ := io.ReadAll(r.Body)
	var payload struct {
		Remarks            string `json:"remarks"`
		URL                string `json:"url"`
		Enabled            bool   `json:"enabled"`
		Type               string `json:"type"`
		AutoUpdateInterval int    `json:"autoUpdateInterval"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		f.writeEnvelope(w, http.StatusBadRequest, false, "json_invalid", "errors.invalidInput", nil)
		return
	}

	f.mu.Lock()
	f.putCalls++
	f.lastUpdateBody = string(body)
	f.lastUpdateMethod = r.Method
	var updated subscriptionView
	found := false
	for i := range f.subscriptions {
		if f.subscriptions[i].ID == id {
			f.subscriptions[i].Remarks = payload.Remarks
			f.subscriptions[i].URL = payload.URL
			f.subscriptions[i].Enabled = payload.Enabled
			f.subscriptions[i].Type = payload.Type
			f.subscriptions[i].AutoUpdateInterval = payload.AutoUpdateInterval
			updated = f.subscriptions[i]
			found = true
			break
		}
	}
	f.mu.Unlock()

	if !found {
		f.writeEnvelope(w, http.StatusNotFound, false, "subscription_not_found", "subscriptions.notFound", nil)
		return
	}
	f.writeEnvelope(w, http.StatusOK, true, "ok", "subscriptions.saved", updated)
}

func (f *fakeServer) handleSubscriptionUpdate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/subscriptions/"), "/update")

	f.mu.Lock()
	f.updateCalls++
	if f.updateBusyRemaining > 0 {
		f.updateBusyRemaining--
		f.mu.Unlock()
		f.writeEnvelope(w, http.StatusConflict, false, "subscription_update_busy", "subscriptions.updateBusy", nil)
		return
	}
	f.operations = append(f.operations, id)
	nodes := f.updateNodes
	delay := f.updateDelay
	f.mu.Unlock()

	f.writeEnvelope(w, http.StatusAccepted, true, "ok", "subscriptions.updateStarted",
		map[string]any{"subscriptionId": id, "useProxy": false})

	go f.finishUpdate(id, nodes, delay)
}

func (f *fakeServer) finishUpdate(id string, nodes int, delay time.Duration) {
	time.Sleep(delay)

	f.mu.Lock()
	defer f.mu.Unlock()
	for i := 0; i < nodes; i++ {
		f.profiles = append(f.profiles, map[string]any{
			"indexId":        id + "-node-" + strconv.Itoa(i+1),
			"remarks":        "node " + strconv.Itoa(i+1),
			"subscriptionId": id,
			"isCurrent":      false,
		})
	}
	for i, operation := range f.operations {
		if operation == id {
			f.operations = append(f.operations[:i], f.operations[i+1:]...)
			break
		}
	}
}

func (f *fakeServer) handleRoutingRules(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/settings/routing-profiles/"), "/rules")
	f.mu.Lock()
	rules := append([]RoutingRule(nil), f.routingRules[id]...)
	f.mu.Unlock()
	f.writeEnvelope(w, http.StatusOK, true, "ok", "routing.rulesLoaded", rules)
}

func (f *fakeServer) resetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loginCount = 0
	f.createCalls = 0
	f.updateCalls = 0
	f.putCalls = 0
}

func newTestClient(t *testing.T, f *fakeServer) *Client {
	t.Helper()
	client := New(f.server.URL+"/", testManagementKey)
	client.http = f.server.Client()
	return client
}

func TestHealth(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	if err := client.Health(context.Background()); err != nil {
		t.Fatalf("Health() error = %v", err)
	}

	f.mu.Lock()
	f.healthStatus = http.StatusServiceUnavailable
	f.mu.Unlock()

	err := client.Health(context.Background())
	var apiError *Error
	if !errors.As(err, &apiError) || apiError.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("Health() error = %v, want HTTP 503 *Error", err)
	}
}

func TestConfigurationErrors(t *testing.T) {
	f := newFakeServer(t)

	tests := []struct {
		name    string
		baseURL string
		secret  string
	}{
		{name: "empty base URL", baseURL: "", secret: "abc"},
		{name: "unsupported scheme", baseURL: "ftp://example.test", secret: "abc"},
		{name: "missing host", baseURL: "http:///api", secret: "abc"},
		{name: "credentials in URL", baseURL: "http://user:pw@example.test", secret: "abc"},
		{name: "query in base URL", baseURL: "http://example.test/?x=1", secret: "abc"},
		{name: "empty secret", baseURL: f.server.URL, secret: " \n "},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := New(test.baseURL, test.secret)
			if err := client.Health(context.Background()); err == nil {
				t.Fatal("Health() error = nil, want configuration error")
			}
		})
	}
}

func TestSecretFormats(t *testing.T) {
	f := newFakeServer(t)

	secrets := []string{
		testManagementKey,
		"  " + testManagementKey + "\n",
		`{"apiKey":"` + testManagementKey + `"}`,
		`{"api_key":"` + testManagementKey + `"}`,
		`{"key":"` + testManagementKey + `"}`,
	}
	for _, secret := range secrets {
		client := New(f.server.URL, secret)
		client.http = f.server.Client()
		f.mu.Lock()
		f.currentProfileID = "node-a"
		f.mu.Unlock()

		current, err := client.Current(context.Background())
		if err != nil {
			t.Fatalf("Current() with secret %q error = %v", secret, err)
		}
		if current != "node-a" {
			t.Fatalf("Current() = %q, want node-a", current)
		}
	}
}

func TestSessionIsCachedAndRecreatedAfterUnauthorized(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	f.mu.Lock()
	f.currentProfileID = "node-a"
	f.mu.Unlock()

	if _, err := client.Current(context.Background()); err != nil {
		t.Fatalf("first Current() error = %v", err)
	}
	if _, err := client.Current(context.Background()); err != nil {
		t.Fatalf("second Current() error = %v", err)
	}

	f.mu.Lock()
	loginCount := f.loginCount
	f.expireNext = true
	f.mu.Unlock()
	if loginCount != 1 {
		t.Fatalf("login count = %d, want 1 cached session", loginCount)
	}

	if _, err := client.Current(context.Background()); err != nil {
		t.Fatalf("Current() after 401 error = %v", err)
	}

	f.mu.Lock()
	loginCount = f.loginCount
	f.mu.Unlock()
	if loginCount != 2 {
		t.Fatalf("login count after 401 = %d, want 2", loginCount)
	}
}

func TestNodesRequestsAllProfiles(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	f.mu.Lock()
	f.profiles = []map[string]any{
		{"indexId": "node-a", "remarks": "Node A", "subscriptionId": "sub-1"},
		{"indexId": "node-b", "remarks": "Node B", "subscriptionId": "sub-2"},
	}
	f.mu.Unlock()

	nodes, err := client.Nodes(context.Background())
	if err != nil {
		t.Fatalf("Nodes() error = %v", err)
	}

	var decoded []map[string]any
	if err := json.Unmarshal([]byte(nodes), &decoded); err != nil {
		t.Fatalf("Nodes() returned invalid JSON: %v (%q)", err, nodes)
	}
	if len(decoded) != 2 {
		t.Fatalf("Nodes() profile count = %d, want 2", len(decoded))
	}

	f.mu.Lock()
	sawAll := f.sawAllProfilesQuery
	f.mu.Unlock()
	if !sawAll {
		t.Fatal("Nodes() did not send subscriptionId= to request all profiles")
	}
}

func TestCurrentEmptySelection(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	current, err := client.Current(context.Background())
	if err != nil {
		t.Fatalf("Current() error = %v", err)
	}
	if current != "" {
		t.Fatalf("Current() = %q, want empty", current)
	}
}

func TestSwitchEscapesIDAndReportsAPIError(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	id := "node/a b"
	if err := client.Switch(context.Background(), id); err != nil {
		t.Fatalf("Switch() error = %v", err)
	}

	f.mu.Lock()
	selected := f.selected
	selectPath := f.selectPath
	f.selectFailCode = "profile_not_found"
	f.mu.Unlock()

	if selected != id {
		t.Fatalf("selected id = %q, want %q", selected, id)
	}
	if !strings.Contains(selectPath, "%2F") || !strings.Contains(selectPath, "%20") {
		t.Fatalf("select path %q did not escape the id", selectPath)
	}

	err := client.Switch(context.Background(), "missing")
	var apiError *Error
	if !errors.As(err, &apiError) {
		t.Fatalf("Switch() error = %v, want *Error", err)
	}
	if apiError.StatusCode != http.StatusConflict || apiError.Code != "profile_not_found" {
		t.Fatalf("Switch() error = %#v, want 409/profile_not_found", apiError)
	}

	if err := client.Switch(context.Background(), " "); err == nil {
		t.Fatal("Switch() accepted an empty id")
	}
}

func TestSubscribeCreatesSubscriptionAndWaitsForNodes(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	previousInterval := pollingInterval
	pollingInterval = 5 * time.Millisecond
	t.Cleanup(func() { pollingInterval = previousInterval })

	subscriptionURL := "https://provider.example/sub?token=do-not-store"
	if err := client.Subscribe(context.Background(), subscriptionURL); err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}

	f.mu.Lock()
	createCalls := f.createCalls
	updateCalls := f.updateCalls
	body := f.lastCreateBody
	subscriptions := append([]subscriptionView(nil), f.subscriptions...)
	f.mu.Unlock()

	if createCalls != 1 || updateCalls != 1 {
		t.Fatalf("create calls = %d, update calls = %d; want 1 and 1", createCalls, updateCalls)
	}
	if len(subscriptions) != 1 {
		t.Fatalf("subscription count = %d, want 1", len(subscriptions))
	}
	if subscriptions[0].URL != subscriptionURL {
		t.Fatalf("stored URL = %q, want %q", subscriptions[0].URL, subscriptionURL)
	}
	if subscriptions[0].AutoUpdateInterval != 1440 {
		t.Fatal("missing daily interval", subscriptions[0].AutoUpdateInterval)
	}
	if subscriptions[0].Type != "subscription" || !subscriptions[0].Enabled {
		t.Fatalf("stored subscription type/enabled = %q/%v", subscriptions[0].Type, subscriptions[0].Enabled)
	}
	if subscriptions[0].Remarks != "provider.example" {
		t.Fatalf("remarks = %q, want host name only", subscriptions[0].Remarks)
	}
	var createPayload struct {
		Remarks string `json:"remarks"`
	}
	if err := json.Unmarshal([]byte(body), &createPayload); err != nil {
		t.Fatalf("invalid create payload: %v", err)
	}
	if strings.Contains(createPayload.Remarks, "do-not-store") {
		t.Fatal("subscription URL token leaked into the remarks payload")
	}
}

func TestSubscribeReusesExistingSubscription(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	previousInterval := pollingInterval
	pollingInterval = 5 * time.Millisecond
	t.Cleanup(func() { pollingInterval = previousInterval })

	subscriptionURL := "https://provider.example/sub"
	f.mu.Lock()
	f.subscriptions = []subscriptionView{{
		ID:      "existing",
		Remarks: "Existing subscription",
		URL:     subscriptionURL,
		Enabled: false,
		Type:    "subscription",
	}}
	f.profiles = []map[string]any{{
		"indexId":        "existing-node",
		"subscriptionId": "existing",
	}}
	f.updateNodes = 0
	f.mu.Unlock()

	if err := client.Subscribe(context.Background(), subscriptionURL); err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}

	f.mu.Lock()
	createCalls := f.createCalls
	putCalls := f.putCalls
	updateCalls := f.updateCalls
	updateMethod := f.lastUpdateMethod
	updateBody := f.lastUpdateBody
	f.mu.Unlock()

	if createCalls != 0 {
		t.Fatalf("created %d duplicate subscriptions, want 0", createCalls)
	}
	if putCalls != 1 || updateCalls != 1 {
		t.Fatalf("PUT calls = %d, update calls = %d; want 1 and 1", putCalls, updateCalls)
	}
	if updateMethod != http.MethodPut {
		t.Fatalf("update method = %s, want PUT", updateMethod)
	}
	var payload struct {
		Enabled            bool   `json:"enabled"`
		Type               string `json:"type"`
		AutoUpdateInterval int    `json:"autoUpdateInterval"`
	}
	if err := json.Unmarshal([]byte(updateBody), &payload); err != nil {
		t.Fatalf("invalid update payload: %v", err)
	}
	if !payload.Enabled || payload.Type != "subscription" || payload.AutoUpdateInterval != 1440 {
		t.Fatalf("update payload enabled/type = %v/%q", payload.Enabled, payload.Type)
	}
}

func TestSubscribeReportsEmptySubscription(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	previousInterval := pollingInterval
	pollingInterval = 5 * time.Millisecond
	t.Cleanup(func() { pollingInterval = previousInterval })

	f.mu.Lock()
	f.updateNodes = 0
	f.mu.Unlock()

	err := client.Subscribe(context.Background(), "https://provider.example/empty")
	if !errors.Is(err, ErrNoNodes) {
		t.Fatalf("Subscribe() error = %v, want ErrNoNodes", err)
	}
}

func TestSubscribeWaitsForConflictingUpdateAndRetries(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	previousInterval := pollingInterval
	pollingInterval = 5 * time.Millisecond
	t.Cleanup(func() { pollingInterval = previousInterval })

	f.mu.Lock()
	f.updateBusyRemaining = 1
	f.operations = []string{""} // update-all is running
	f.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(15 * time.Millisecond)
		f.mu.Lock()
		f.operations = nil
		f.mu.Unlock()
	}()

	if err := client.Subscribe(context.Background(), "https://provider.example/busy"); err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	<-done

	f.mu.Lock()
	updateCalls := f.updateCalls
	f.mu.Unlock()
	if updateCalls != 2 {
		t.Fatalf("update calls = %d, want 2 (busy then retry)", updateCalls)
	}
}

func TestWrongManagementKey(t *testing.T) {
	f := newFakeServer(t)
	client := New(f.server.URL, "wrong-key-123456")
	client.http = f.server.Client()

	_, err := client.Current(context.Background())
	var apiError *Error
	if !errors.As(err, &apiError) {
		t.Fatalf("Current() error = %v, want *Error", err)
	}
	if apiError.StatusCode != http.StatusUnauthorized || apiError.Code != "management_key_invalid" {
		t.Fatalf("Current() error = %#v, want 401/management_key_invalid", apiError)
	}
}

func TestContextCancellation(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := client.Health(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Health(canceled) error = %v, want context.Canceled", err)
	}
	if err := client.Subscribe(ctx, "https://provider.example/sub"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Subscribe(canceled) error = %v, want context.Canceled", err)
	}
}

func TestEnsureSubscriptionSchedulePreservesExistingSubscriptions(t *testing.T) {
	f := newFakeServer(t)
	f.subscriptions = []subscriptionView{
		{ID: "old", Remarks: "Existing", URL: "https://example.test/sub?token=secret", Enabled: true, Type: "subscription"},
		{ID: "disabled", Remarks: "Disabled", URL: "https://example.test/disabled", Type: "subscription"},
		{ID: "group", Remarks: "Manual nodes", Enabled: true, Type: "group"},
		{ID: "daily", Remarks: "Daily", URL: "https://example.test/daily", Enabled: true, Type: "subscription", AutoUpdateInterval: 1440},
	}
	client := newTestClient(t, f)
	for range 2 {
		if err := client.EnsureSubscriptionSchedule(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	// Recreating the client also must not rewrite persisted daily schedules.
	if err := newTestClient(t, f).EnsureSubscriptionSchedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putCalls != 1 || f.createCalls != 0 || f.updateCalls != 0 {
		t.Fatal(f.putCalls, f.createCalls, f.updateCalls)
	}
	if f.subscriptions[0].AutoUpdateInterval != 1440 || f.subscriptions[0].URL != "https://example.test/sub?token=secret" || f.subscriptions[1].AutoUpdateInterval != 0 || f.subscriptions[2].AutoUpdateInterval != 0 {
		t.Fatal("subscription schedule changed incorrectly")
	}
}

func TestRefreshSubscriptionsUsesSavedURLs(t *testing.T) {
	f := newFakeServer(t)
	f.subscriptions = []subscriptionView{
		{ID: "old", Remarks: "Existing", URL: "https://example.test/sub?token=secret", Enabled: true, Type: "subscription"},
		{ID: "disabled", Remarks: "Disabled", URL: "https://example.test/disabled", Type: "subscription"},
		{ID: "group", Remarks: "Manual nodes", Enabled: true, Type: "group"},
	}
	client := newTestClient(t, f)
	previousInterval := pollingInterval
	pollingInterval = 5 * time.Millisecond
	t.Cleanup(func() { pollingInterval = previousInterval })
	if err := client.RefreshSubscriptions(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createCalls != 0 || f.putCalls != 1 || f.updateCalls != 1 || f.subscriptions[0].AutoUpdateInterval != 1440 {
		t.Fatal(f.createCalls, f.putCalls, f.updateCalls)
	}
}
