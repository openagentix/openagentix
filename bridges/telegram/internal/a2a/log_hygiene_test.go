package a2a

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// What the agent says never goes into an error: the caller logs the error, and a log is read by more people than a chat.

func TestSend_FailedTaskErrorHasTheStateOnly(t *testing.T) {
	srv := fakeAgent(t, 200, `{"jsonrpc":"2.0","id":"1","result":{"task":{"contextId":"c","status":{"state":"TASK_STATE_FAILED","message":{"parts":[{"text":"SENTINEL-TEXT"}]}}}}}`, nil)
	defer srv.Close()
	_, _, err := NewClient(srv.URL, "", srv.Client()).Send(context.Background(), "", "hi")
	if err == nil || strings.Contains(err.Error(), "SENTINEL-TEXT") {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(err.Error(), "TASK_STATE_FAILED") {
		t.Fatalf("the state must stay in the error: %v", err)
	}
}

func TestSend_RPCErrorHasTheCodeOnly(t *testing.T) {
	srv := fakeAgent(t, 200, `{"jsonrpc":"2.0","id":"1","error":{"code":-32000,"message":"SENTINEL-TEXT"}}`, nil)
	defer srv.Close()
	_, _, err := NewClient(srv.URL, "", srv.Client()).Send(context.Background(), "", "hi")
	var re *RPCError
	if !errors.As(err, &re) || re.Code != -32000 {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "SENTINEL-TEXT") {
		t.Fatalf("the agent's message is in the error text: %v", err)
	}
	if !strings.Contains(err.Error(), "-32000") {
		t.Fatalf("the code must stay in the error: %v", err)
	}
	if re.Message != "SENTINEL-TEXT" {
		t.Fatalf("the message stays in the struct for the callers that test it: %q", re.Message)
	}
}
