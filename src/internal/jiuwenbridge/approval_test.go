package jiuwenbridge

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSessionAuthorizerRoutesExactApprovalAndRejectsBadKeys(t *testing.T) {
	var seen RequestApproval
	authorizer, err := newSessionAuthorizer(func(request RequestApproval) bool {
		seen = request
		return request.Kind == "patch"
	})
	if err != nil {
		t.Fatal(err)
	}
	defer authorizer.Close()

	request := RequestApproval{
		ID: "req-1", Kind: "patch", Tier: 1,
		Description: "创建 config/app.env",
		Diff:        "--- a/config/app.env\n+++ b/config/app.env\n",
	}
	payload, _ := json.Marshal(request)
	post := func(token string) int {
		req, reqErr := http.NewRequest(http.MethodPost, authorizer.URL(),
			bytes.NewReader(payload))
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		response, reqErr := http.DefaultClient.Do(req)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		defer response.Body.Close()
		return response.StatusCode
	}

	if status := post("wrong"); status != http.StatusUnauthorized {
		t.Fatalf("bad key status = %d", status)
	}
	if seen.ID != "" {
		t.Fatal("unauthorized request reached the session callback")
	}
	if status := post(authorizer.Token()); status != http.StatusOK {
		t.Fatalf("valid key status = %d", status)
	}
	if seen.ID != request.ID || seen.Kind != request.Kind ||
		seen.Description != request.Description || seen.Diff != request.Diff {
		t.Fatalf("approval payload altered: %+v", seen)
	}
	if !strings.HasPrefix(authorizer.URL(), "http://127.0.0.1:") {
		t.Fatalf("approval endpoint is not loopback-only: %q", authorizer.URL())
	}
}
