// Package registrygw renders the tool gateways of the governed registry (ADR 0033 Amendment 7): one gateway for each served team profile version, in the
// tools namespace, through the tools adapter. It holds platform words only; every upstream object and its name is the adapter's.
//
// It never reads a Secret and has no type that can name one: the only resources it can write are those the adapter lists, and it refuses any other.
package registrygw

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
)

// Gateway is what the adapter needs to render the tool gateway of one profile version. The reconciler fills it from the decision logic and from the
// objects of the registry; the adapter knows nothing of the registry's rules.
type Gateway struct {
	Namespace string // the namespace of the profile version
	Profile   string // the profile item
	Version   string // the version string
	Hash      string // the content hash of the profile version
	// Name is the derived name of the gateway (the adapter's GatewayName). Audience is the audience of the tokens its callers present: the same name.
	Name     string
	Audience string
	Servers  []GatewayServer
	// LinkFingerprint is a short hash of what the link to the gateway says (the runtime's tool server object, Amendment 10). The adapter mixes it into the seal, so
	// a changed link makes the gateway written again. Empty when there is no link.
	LinkFingerprint string
}

// GatewayServer is one server version a gateway draws tools from.
type GatewayServer struct {
	Namespace string // the namespace of the server version
	Item      string // the server item
	Object    string // the name of the server version object
	Hash      string // its content hash
	URL       string
	Transport string
	// AllowPrivate is set only for a server whose host is inside the cluster and whose origin the operator listed. The reconciler decides it.
	AllowPrivate bool
	Credential   *GatewayCredential
	Tools        []string // the tool names the profile takes from this server version
}

// GatewayCredential names where the gateway finds the credential of a remote server: the header, and the Secret (its derived name) and the key in it.
type GatewayCredential struct{ Header, Key, SecretName string }

// Rendered is the objects of one gateway. Primary is the gateway object itself. Children are written after it exists, with it as owner, so that one delete
// of the gateway removes them all.
type Rendered struct {
	Primary kube.Manifest
	// Draft is the same gateway object without the render annotation. It is written first; Primary (the seal) is written once all the children are, so that
	// the annotation says "all seven objects were written".
	Draft    kube.Manifest
	Children []kube.Manifest
	// Entries are the names of the backends of the gateway, in the order of Gateway.Servers. The gateway's report is read by these names.
	Entries []string
	// Tools are the tool names as an agent sees them, sorted.
	Tools []string
	// Fingerprint is the first 16 hex of the hash of the rendered objects, apart from the owner references. It is also the value of the render annotation.
	Fingerprint string
}

// LinkAdapter is what the runtime adapter provides to link a gateway to the agents (ADR 0033 Amendment 10, point 6): one object for each gateway, in the agents
// namespace, with the gateway's own name. The reconciler adds the name, the namespace, the labels and the annotations; the adapter gives the kind and the spec.
type LinkAdapter interface {
	// LinkResource is the kind of the link.
	LinkResource() kube.Resource
	// LinkSpec is the spec of the link to the gateway reachable at url, for callers whose token has the given audience.
	LinkSpec(url, audience string) map[string]any
}

// Identity is what a gateway object says about the profile version it was made for.
type Identity struct {
	Namespace, Profile, Version, Hash, Fingerprint string
}

// State is what a gateway reports about itself. Ready is "True", "False" or "Unknown". Backends are "true", "false" or "unknown" for each entry name.
type State struct {
	Ready    string
	Message  string
	Backends map[string]string
}

// Adapter is what the tools adapter provides to render and read tool gateways.
type Adapter interface {
	// GatewayName is the derived name of the gateway for a profile version.
	GatewayName(namespace, profile, version string) string
	// LinkURL is where a caller reaches the gateway of that name.
	LinkURL(gateway string) string
	// GatewayObjects renders a gateway. With an owner uid the children name the primary as their owner.
	GatewayObjects(g Gateway, ownerUID string) (Rendered, error)
	// GatewayResources lists every kind the adapter writes, the gateway's own kind first. The controller can write nothing else.
	GatewayResources() []kube.Resource
	// GatewaySelector is the label selector of the gateways the controller made.
	GatewaySelector() string
	// GatewayIdentity reads the identity of a gateway object. ok is true only for an object that is exactly one the controller made (its labels, its four
	// annotations, and a name that is the derived name of that identity).
	GatewayIdentity(o kube.Object) (Identity, bool)
	// OwnedIdentity reads the identity of any object of a gateway (a child): the identity annotations, and the name of the gateway in its label.
	OwnedIdentity(o kube.Object) (id Identity, gateway string, ok bool)
	// GatewayState reads a gateway's own report from the object. entries are the backends the gateway must have ready.
	GatewayState(o kube.Object, entries []string) State
}

// Kube is the part of the cluster the reconciler uses, in the tools namespace and nothing else. It has no method that can read a Secret, and its
// implementation refuses to write any kind the adapter did not list. A kind is a number: 0 is the gateway, the others are the kinds written for it, in the
// order of the adapter's list. The list and the watch of every kind use one label selector, so the reconciler sees the controller's own objects and no others.
type Kube interface {
	// Kinds is the number of kinds the controller writes for a gateway, the gateway's own included.
	Kinds() int
	// List lists the controller's own objects of a kind (by label), and returns the resourceVersion to watch from.
	List(ctx context.Context, kind int) ([]kube.Object, string, error)
	// Watch watches the same objects the list shows.
	Watch(ctx context.Context, kind int, rv string) (*kube.Stream, error)
	// GetGateway reads one gateway: the reconciler needs its uid to name it as the owner of the rest.
	GetGateway(ctx context.Context, name string) (kube.Object, error)
	// Lookup reads what is at the name of an object of the render, whoever made it: the live state from the API server (a list by metadata.name with no label
	// selector), never the label-selected cache. nil means that nothing is there.
	Lookup(ctx context.Context, m kube.Manifest) (kube.Object, error)
	// Apply writes one object with server-side apply and returns what the API server kept. The namespace is the tools namespace.
	Apply(ctx context.Context, m kube.Manifest) (kube.Object, error)
	// DryRunApply sends what Apply would send with dryRun=All. It runs authorization, admission and validation as the real request does and writes nothing. It
	// needs the same right as Apply and no other (ADR 0033 Amendment 9).
	DryRunApply(ctx context.Context, m kube.Manifest) error
	// DeleteIfUID removes the object at the name of m only while it still has the uid. It is the only delete there is: none works by name, so an object that
	// somebody else made at a name is never removed (ADR 0033 Amendment 8).
	DeleteIfUID(ctx context.Context, m kube.Manifest, uid string) error
}

// ErrNotAllowed is the error of a write of a kind the adapter did not list, or outside the tools namespace.
var ErrNotAllowed = errors.New("registry gateways: this object is not one the controller may write")

// KubeClient is the part of the REST client that the implementation of Kube uses.
type KubeClient interface {
	ListAll(ctx context.Context, r kube.Resource, ns, selector string, pageSize, maxItems int) ([]kube.Object, string, error)
	WatchSelected(ctx context.Context, r kube.Resource, ns, selector, rv string) (*kube.Stream, error)
	Get(ctx context.Context, r kube.Resource, ns, name string) (kube.Object, error)
	ApplyObject(ctx context.Context, r kube.Resource, ns, name string, obj kube.Object) (kube.Object, error)
	ApplyDryRun(ctx context.Context, r kube.Resource, ns, name string, obj kube.Object) error
	ListNamed(ctx context.Context, r kube.Resource, ns, name string) ([]kube.Object, error)
	DeleteUID(ctx context.Context, r kube.Resource, ns, name, uid string) error
}

type clusterKube struct {
	c        KubeClient
	ns       string
	res      []kube.Resource
	nss      []string // the namespace of each kind: the tools namespace, except for the link kinds
	selector string
	allowed  map[string]string // "group/plural" -> the one namespace it may be written in
}

// NamespacedKind is a kind the controller writes in a namespace other than the tools namespace: the link of a gateway, in the agents namespace.
type NamespacedKind struct {
	Resource  kube.Resource
	Namespace string
}

// NewKube returns the implementation of Kube for the tools namespace. resources are the kinds the adapter writes, the gateway's own first; extra are the kinds
// that are written in one other namespace each (after the others, in order). It refuses a list that holds Secrets, so no mistake in an adapter can give the
// controller a way to write one, and it refuses to write a kind outside its own namespace.
func NewKube(c KubeClient, toolsNamespace string, resources []kube.Resource, selector string, extra ...NamespacedKind) (Kube, error) {
	if toolsNamespace == "" || len(resources) == 0 {
		return nil, errors.New("registry gateways: a tools namespace and the kinds to write are required")
	}
	k := &clusterKube{c: c, ns: toolsNamespace, res: append([]kube.Resource(nil), resources...), selector: selector, allowed: map[string]string{}}
	for range resources {
		k.nss = append(k.nss, toolsNamespace)
	}
	for _, x := range extra {
		if x.Namespace == "" {
			return nil, errors.New("registry gateways: a kind in another namespace needs its namespace")
		}
		k.res, k.nss = append(k.res, x.Resource), append(k.nss, x.Namespace)
	}
	for i, r := range k.res {
		if strings.EqualFold(r.Plural, "secrets") || strings.EqualFold(r.Kind, "Secret") || !r.Namespaced {
			return nil, fmt.Errorf("registry gateways: the kind %s/%s is refused: the controller never writes a Secret and writes namespaced kinds only", r.Group, r.Plural)
		}
		if _, dup := k.allowed[r.Group+"/"+r.Plural]; dup {
			return nil, fmt.Errorf("registry gateways: the kind %s/%s is listed twice", r.Group, r.Plural)
		}
		k.allowed[r.Group+"/"+r.Plural] = k.nss[i]
	}
	return k, nil
}

func (k *clusterKube) Kinds() int { return len(k.res) }

func (k *clusterKube) List(ctx context.Context, kind int) ([]kube.Object, string, error) {
	if kind < 0 || kind >= len(k.res) {
		return nil, "", ErrNotAllowed
	}
	return k.c.ListAll(ctx, k.res[kind], k.nss[kind], k.selector, 500, 10000)
}

func (k *clusterKube) Watch(ctx context.Context, kind int, rv string) (*kube.Stream, error) {
	if kind < 0 || kind >= len(k.res) {
		return nil, ErrNotAllowed
	}
	return k.c.WatchSelected(ctx, k.res[kind], k.nss[kind], k.selector, rv)
}

func (k *clusterKube) GetGateway(ctx context.Context, name string) (kube.Object, error) {
	return k.c.Get(ctx, k.res[0], k.ns, name)
}

// nsOf is the one namespace a manifest may be written in ("" when its kind is not one the controller writes), and ok says the manifest is in it.
func (k *clusterKube) nsOf(m kube.Manifest) string {
	ns, known := k.allowed[m.Resource.Group+"/"+m.Resource.Plural]
	if !known || (m.Namespace != "" && m.Namespace != ns) {
		return ""
	}
	return ns
}

func (k *clusterKube) ok(m kube.Manifest) bool { return k.nsOf(m) != "" }

func (k *clusterKube) Apply(ctx context.Context, m kube.Manifest) (kube.Object, error) {
	ns := k.nsOf(m)
	if ns == "" {
		return nil, ErrNotAllowed
	}
	return k.c.ApplyObject(ctx, m.Resource, ns, kube.Meta(m.Object).String("name"), m.Object)
}

func (k *clusterKube) DryRunApply(ctx context.Context, m kube.Manifest) error {
	ns := k.nsOf(m)
	if ns == "" {
		return ErrNotAllowed
	}
	return k.c.ApplyDryRun(ctx, m.Resource, ns, kube.Meta(m.Object).String("name"), m.Object)
}

func (k *clusterKube) Lookup(ctx context.Context, m kube.Manifest) (kube.Object, error) {
	ns := k.nsOf(m)
	if ns == "" {
		return nil, ErrNotAllowed
	}
	name := kube.Meta(m.Object).String("name")
	items, err := k.c.ListNamed(ctx, m.Resource, ns, name)
	if err != nil {
		return nil, err
	}
	for _, o := range items {
		if kube.Meta(o).String("name") == name {
			return o, nil
		}
	}
	return nil, nil
}

func (k *clusterKube) DeleteIfUID(ctx context.Context, m kube.Manifest, uid string) error {
	ns := k.nsOf(m)
	if ns == "" || uid == "" {
		return ErrNotAllowed
	}
	return k.c.DeleteUID(ctx, m.Resource, ns, kube.Meta(m.Object).String("name"), uid)
}
