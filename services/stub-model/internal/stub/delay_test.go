package stub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// slowJSON: a scenario whose tool call waits 20 s and whose answer waits 15 s.
const slowJSON = `{"scenarios":[{
  "name":"slow",
  "match":{"user":"(?i)slow turn"},
  "steps":[{"tool":"get_case","delay_ms":20000,"args":{"case_id":"x"}}],
  "answer_delay_ms":15000,
  "answers":[{"text":"done"}]}]}`

const toolsOne = `"tools":[{"type":"function","function":{"name":"ops_get_case"}}]`

type clock struct{ waits []time.Duration }

func (c *clock) sleep(_ context.Context, d time.Duration) { c.waits = append(c.waits, d) }

func loadSetErr(t *testing.T, doc string) (*Set, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(p, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadScenarios(p)
}

func TestDelayIsAppliedBeforeToolCallAndBeforeAnswer(t *testing.T) {
	set := loadSet(t, slowJSON)
	c := &clock{}
	set.sleep = c.sleep
	h := NewWithScenarios(set)
	post(t, h, `{"model":"m","messages":[{"role":"user","content":"slow turn"}],`+toolsOne+`}`)
	post(t, h, `{"model":"m","messages":[{"role":"user","content":"slow turn"},{"role":"tool","tool_call_id":"a","content":"{}"}],`+toolsOne+`}`)
	if len(c.waits) != 2 || c.waits[0] != 20*time.Second || c.waits[1] != 15*time.Second {
		t.Fatalf("waits: %v", c.waits)
	}
}

func TestNoDelayWhenNotSet(t *testing.T) {
	set := loadSet(t, disputeJSON)
	c := &clock{}
	set.sleep = c.sleep
	h := NewWithScenarios(set)
	post(t, h, `{"model":"m","messages":[{"role":"system","content":"dispute analyst"},{"role":"user","content":"dispute D-1"}],`+tools3+`}`)
	post(t, h, `{"model":"m","messages":[{"role":"user","content":"Look up known vulnerabilities of lodash 4.17.20 (npm)"}]}`)
	if len(c.waits) != 0 {
		t.Fatalf("a scenario without delays must not wait: %v", c.waits)
	}
}

func TestDelayAboveTheLimitOrNegativeIsRefusedAtLoad(t *testing.T) {
	for name, doc := range map[string]string{
		"step too long":   strings.Replace(slowJSON, `"delay_ms":20000`, `"delay_ms":120001`, 1),
		"answer too long": strings.Replace(slowJSON, `"answer_delay_ms":15000`, `"answer_delay_ms":120001`, 1),
		"negative":        strings.Replace(slowJSON, `"delay_ms":20000`, `"delay_ms":-1`, 1),
	} {
		if _, err := loadSetErr(t, doc); err == nil || !strings.Contains(err.Error(), "delay") {
			t.Errorf("%s: want a delay error, got %v", name, err)
		}
	}
	if _, err := loadSetErr(t, strings.Replace(slowJSON, `20000`, `120000`, 1)); err != nil {
		t.Errorf("120000 ms must be accepted: %v", err)
	}
}

func TestDelayEndsWhenTheClientGoesAway(t *testing.T) {
	set := loadSet(t, strings.Replace(slowJSON, `20000`, `60000`, 1))
	h := NewWithScenarios(set) // the real sleeper
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"slow turn"}],`+toolsOne+`}`)).WithContext(ctx)
	start := time.Now()
	h.ServeHTTP(httptest.NewRecorder(), req)
	if time.Since(start) > 5*time.Second {
		t.Fatalf("the handler kept waiting after the client left")
	}
}
