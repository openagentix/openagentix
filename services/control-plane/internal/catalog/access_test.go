package catalog

import (
	"strings"
	"testing"
)

const accessGood = `{"maxAgents": 1, "access": {
  "callerNamespaces": ["ci", "teams"], "allowedMethods": ["SendMessage", "SendStreamingMessage", "GetTask"], "maxGrants": 30,
  "gateNamespace": "openagentix-governance",
  "grantees": [{"name": "console", "serviceAccount": {"namespace": "openagentix-system", "name": "openagentix-console"}, "userId": {"prefix": "console:"}, "methods": ["SendMessage"]}],
  "reserved": {"serviceAccounts": ["openagentix-gateway/telegram-bridge"], "userIds": [{"owner": "openagentix-gateway/telegram-bridge", "prefix": "telegram:"}, {"owner": "key:kourier-x", "fixed": "kourier:x"}]}
}}`

func TestPolicyWithoutAccessHasNone(t *testing.T) {
	p, err := LoadPolicy(write(t, `{"maxAgents": 1}`))
	if err != nil || p.Access != nil {
		t.Fatalf("the access block is absent by default (the feature is off): %+v %v", p.Access, err)
	}
}

func TestPolicyAccessLoads(t *testing.T) {
	p, err := LoadPolicy(write(t, accessGood))
	if err != nil {
		t.Fatal(err)
	}
	a := p.Access
	if a == nil || a.MaxGrants != 30 || a.GateNamespace != "openagentix-governance" || len(a.CallerNamespaces) != 2 || len(a.Grantees) != 1 || len(a.Reserved.UserIDs) != 2 {
		t.Fatalf("%+v", a)
	}
}

func TestPolicyAccessRefusals(t *testing.T) {
	cases := map[string]struct{ from, to, want string }{
		"caller namespace not a label":  {`"ci", "teams"`, `"ci", "Bad_One"`, "callerNamespaces"},
		"caller namespace twice":        {`"ci", "teams"`, `"ci", "ci"`, "callerNamespaces"},
		"kube-system":                   {`"ci", "teams"`, `"ci", "kube-system"`, "kube-system"},
		"method ListTasks":              {`"GetTask"`, `"ListTasks"`, "allowedMethods"},
		"method push config":            {`"GetTask"`, `"CreateTaskPushNotificationConfig"`, "allowedMethods"},
		"method unknown":                {`"GetTask"`, `"Fly"`, "allowedMethods"},
		"method twice":                  {`"GetTask"`, `"SendMessage"`, "allowedMethods"},
		"no methods":                    {`["SendMessage", "SendStreamingMessage", "GetTask"]`, `[]`, "allowedMethods"},
		"maxGrants zero":                {`"maxGrants": 30`, `"maxGrants": 0`, "maxGrants"},
		"maxGrants 32 x 16 > 500":       {`"maxGrants": 30`, `"maxGrants": 32`, "maxGrants"},
		"gate namespace missing":        {`"gateNamespace": "openagentix-governance",`, ``, "gateNamespace"},
		"grantee wider than the list":   {`"methods": ["SendMessage"]}]`, `"methods": ["ListTasks"]}]`, "grantee"},
		"grantee without prefix":        {`"userId": {"prefix": "console:"}`, `"userId": {"exact": "console:x"}`, "grantee"},
		"grantee prefix without colon":  {`"prefix": "console:"}, "methods"`, `"prefix": "console"}, "methods"`, "grantee"},
		"reserved user id without kind": {`{"owner": "key:kourier-x", "fixed": "kourier:x"}`, `{"owner": "key:kourier-x"}`, "reserved"},
		"reserved bad service account":  {`"openagentix-gateway/telegram-bridge"]`, `"nope"]`, "reserved"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(accessGood, c.from) {
				t.Fatalf("test is broken: %q not in the base policy", c.from)
			}
			_, err := LoadPolicy(write(t, strings.Replace(accessGood, c.from, c.to, 1)))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error naming %q, got %v", c.want, err)
			}
		})
	}
}

func TestPolicyAccessUnknownKeysAreRefused(t *testing.T) {
	_, err := LoadPolicy(write(t, strings.Replace(accessGood, `"maxGrants": 30`, `"maxGrants": 30, "extra": 1`, 1)))
	if err == nil {
		t.Fatal("a misspelt policy key must stop the controller, not be dropped")
	}
}
