package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// TestIntegrationRealV2rayN exercises the client against a running
// v2rayN.WebAPI 8.0.5 instance. It is skipped unless both environment
// variables are set:
//
//	TELEVAULT_V2RAYN_API_URL=http://127.0.0.1:15080
//	TELEVAULT_V2RAYN_API_KEY=<Management Key>
//
// The test registers a local subscription server, imports a VLESS profile via
// Subscribe, verifies Nodes, and optionally switches to the imported profile
// when TELEVAULT_V2RAYN_TEST_SWITCH=1 is set (requires an Xray executable in
// the WebAPI's bin tree).
func TestIntegrationRealV2rayN(t *testing.T) {
	baseURL := os.Getenv("TELEVAULT_V2RAYN_API_URL")
	key := os.Getenv("TELEVAULT_V2RAYN_API_KEY")
	if baseURL == "" || key == "" {
		t.Skip("set TELEVAULT_V2RAYN_API_URL and TELEVAULT_V2RAYN_API_KEY to run")
	}

	client := New(baseURL, key)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	if err := client.Health(ctx); err != nil {
		t.Fatalf("Health() against real v2rayN: %v", err)
	}

	current, err := client.Current(ctx)
	if err != nil {
		t.Fatalf("Current() against real v2rayN: %v", err)
	}
	t.Logf("current profile: %q", current)

	nodes, err := client.Nodes(ctx)
	if err != nil {
		t.Fatalf("Nodes() against real v2rayN: %v", err)
	}
	var before []map[string]any
	if err := json.Unmarshal([]byte(nodes), &before); err != nil {
		t.Fatalf("Nodes() returned invalid JSON: %v", err)
	}
	t.Logf("profiles before subscribe: %d", len(before))

	nodeName := fmt.Sprintf("televault-integration-%d", time.Now().UnixNano())
	subscription := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = fmt.Fprintf(w,
			"vless://11111111-1111-1111-1111-111111111111@127.0.0.1:443"+
				"?encryption=none&security=none&type=tcp#%s\n", nodeName)
	}))
	defer subscription.Close()

	if err := client.Subscribe(ctx, subscription.URL+"/nodes"); err != nil {
		t.Fatalf("Subscribe() against real v2rayN: %v", err)
	}
	// Re-subscribing to the same URL must refresh the existing subscription
	// instead of creating a duplicate.
	if err := client.Subscribe(ctx, subscription.URL+"/nodes"); err != nil {
		t.Fatalf("second Subscribe() against real v2rayN: %v", err)
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("not a subscription\n"))
	}))
	defer empty.Close()
	if err := client.Subscribe(ctx, empty.URL+"/empty"); !errors.Is(err, ErrNoNodes) {
		t.Fatalf("Subscribe(empty) error = %v, want ErrNoNodes", err)
	}

	// Prove that Nodes uses subscriptionId= (empty) rather than the currently
	// selected group. Import a profile outside the subscription group, select
	// that group, and compare the unfiltered API result with Nodes.
	subscriptions, err := client.listSubscriptions(ctx)
	if err != nil {
		t.Fatalf("listSubscriptions() against real v2rayN: %v", err)
	}
	var subscriptionID string
	for _, item := range subscriptions {
		if item.URL == subscription.URL+"/nodes" {
			if item.AutoUpdateInterval != 1440 {
				t.Fatalf("daily interval not persisted: %d", item.AutoUpdateInterval)
			}
			subscriptionID = item.ID
			break
		}
	}
	if subscriptionID == "" {
		t.Fatal("subscription created by Subscribe was not found")
	}

	manualName := fmt.Sprintf("televault-manual-%d", time.Now().UnixNano())
	manualURI := fmt.Sprintf(
		"vless://22222222-2222-2222-2222-222222222222@127.0.0.1:8443"+
			"?encryption=none&security=none&type=tcp#%s", manualName)
	if _, err := client.doJSON(ctx, http.MethodPost, "/api/profiles/import", nil, map[string]any{
		"content":        manualURI,
		"subscriptionId": "",
		"isSubscription": false,
	}, true); err != nil {
		t.Fatalf("importing a manual profile against real v2rayN: %v", err)
	}
	if _, err := client.doJSON(ctx, http.MethodPut, "/api/profile-groups/current", nil, map[string]any{
		"subscriptionId": subscriptionID,
	}, true); err != nil {
		t.Fatalf("selecting a profile group against real v2rayN: %v", err)
	}

	allNodes, err := client.Nodes(ctx)
	if err != nil {
		t.Fatalf("Nodes() with a selected group: %v", err)
	}
	groupData, err := client.doJSON(ctx, http.MethodGet, "/api/profiles", nil, nil, true)
	if err != nil {
		t.Fatalf("GET /api/profiles with the selected group: %v", err)
	}
	var allProfiles, groupProfiles []json.RawMessage
	if err := json.Unmarshal([]byte(allNodes), &allProfiles); err != nil {
		t.Fatalf("Nodes() returned invalid JSON: %v", err)
	}
	if err := json.Unmarshal(groupData, &groupProfiles); err != nil {
		t.Fatalf("selected-group profile response is invalid: %v", err)
	}
	if len(allProfiles) <= len(groupProfiles) {
		t.Fatalf("Nodes() returned %d profiles, selected group returned %d; empty subscriptionId did not select all groups",
			len(allProfiles), len(groupProfiles))
	}
	if _, err := client.doJSON(ctx, http.MethodPut, "/api/profile-groups/current", nil, map[string]any{
		"subscriptionId": "",
	}, true); err != nil {
		t.Fatalf("resetting the profile group against real v2rayN: %v", err)
	}

	nodes, err = client.Nodes(ctx)
	if err != nil {
		t.Fatalf("Nodes() after Subscribe: %v", err)
	}
	var after []struct {
		IndexID string `json:"indexId"`
		Remarks string `json:"remarks"`
	}
	if err := json.Unmarshal([]byte(nodes), &after); err != nil {
		t.Fatalf("Nodes() after Subscribe returned invalid JSON: %v", err)
	}

	var importedID string
	for _, profile := range after {
		if profile.Remarks == nodeName {
			importedID = profile.IndexID
			break
		}
	}
	if importedID == "" {
		t.Fatalf("subscribed node not found in %d profiles", len(after))
	}
	t.Logf("imported profile: %s", importedID)

	if os.Getenv("TELEVAULT_V2RAYN_TEST_SWITCH") != "1" {
		return
	}
	if err := client.Switch(ctx, importedID); err != nil {
		t.Fatalf("Switch() against real v2rayN: %v", err)
	}
	var apiError *Error
	if err := client.Switch(ctx, "missing-profile-id"); !errors.As(err, &apiError) ||
		apiError.StatusCode != http.StatusConflict || apiError.Code != "profile_not_found" {
		t.Fatalf("Switch(missing) error = %v, want HTTP 409 profile_not_found", err)
	}
	current, err = client.Current(ctx)
	if err != nil {
		t.Fatalf("Current() after Switch: %v", err)
	}
	if current != importedID {
		t.Fatalf("Current() = %q, want %q", current, importedID)
	}
}
