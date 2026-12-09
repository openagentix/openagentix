package platform

import (
	"encoding/json"
	"testing"
)

// A profile with an endpoint tool of a tool group of its own is not in tools.toolhive.profiles (a built agent may not
// use it), but a chart agent uses it. The catalog lists it under chartProfiles so the console can show it.
const chartCatalog = `{"tools":{"toolhive":{"codeModeTool":"execute_tool_script",
 "profiles":[{"name":"lookup","toolServer":"toolhive-vmcp-lookup","codeMode":false,"tools":["a"]}],
 "chartProfiles":[{"name":"disputes","toolServer":"toolhive-vmcp-disputes","codeMode":false,"tools":["records_get_case"]}]}}}`

func TestChartProfilesAreShownAndNeverOffered(t *testing.T) {
	var c Catalog
	if err := json.Unmarshal([]byte(chartCatalog), &c); err != nil {
		t.Fatal(err)
	}
	if len(c.ToolProfiles()) != 1 || c.ToolProfiles()[0].Name != "lookup" {
		t.Fatalf("the selectable profiles must stay as they were: %+v", c.ToolProfiles())
	}
	if _, ok := c.Profile("disputes"); ok {
		t.Fatal("Profile resolves what a built agent may select: a chart-only profile must not be there")
	}
	s := Summarize(Both{Catalog: c}, false)
	if len(s.Profiles) != 1 || s.Profiles[0].Name != "lookup" {
		t.Fatalf("Summary.Profiles is what the builder offers: %+v", s.Profiles)
	}
	if len(s.ChartProfiles) != 1 || s.ChartProfiles[0].Name != "disputes" || len(s.ChartProfiles[0].Tools) != 1 {
		t.Fatalf("Summary.ChartProfiles: %+v", s.ChartProfiles)
	}
	by := c.ProfileByServer()
	if by["toolhive-vmcp-disputes"] != "disputes" || by["toolhive-vmcp-lookup"] != "lookup" {
		t.Fatalf("a chart agent's tool server must map to its profile, chart-only ones included: %v", by)
	}
	j, _ := json.Marshal(Summarize(Both{}, false))
	var m map[string]any
	_ = json.Unmarshal(j, &m)
	if v, ok := m["chartProfiles"].([]any); !ok || len(v) != 0 {
		t.Fatalf("chartProfiles must be [] and not null: %s", j)
	}
}
