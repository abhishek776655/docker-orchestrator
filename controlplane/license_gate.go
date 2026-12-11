package controlplane

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"

	"github.com/abhishek/hardware-aware-container-orchestrator/licensing"
	"github.com/abhishek/hardware-aware-container-orchestrator/model"
)

// licenseGate serializes the two checks so concurrent requests cannot both
// take the last slot. pending holds project names whose first deploy is in
// flight: they count before their workloads are stored.
type licenseGate struct {
	mu      sync.Mutex
	pending map[string]int
}

// WithLicenseManager turns limits on. Without one the cluster is unlimited.
func (svc *Service) WithLicenseManager(m *LicenseManager) *Service {
	svc.license = m
	return svc
}

func (svc *Service) limits() licensing.Limits {
	if svc.license == nil {
		return licensing.Unlimited()
	}
	return svc.license.Limits()
}

// LimitError is a refusal to add a node or project; the API answers 402.
type LimitError struct {
	Kind    string // "nodes" or "projects"
	Have    int
	Max     int
	Limits  licensing.Limits
	Upgrade string
}

func (e *LimitError) Error() string {
	noun := e.Kind
	if e.Max == 1 {
		noun = noun[:len(noun)-1]
	}
	msg := fmt.Sprintf("%s plan allows %d %s (you have %d)", e.Limits.Plan, e.Max, noun, e.Have)
	switch e.Limits.State {
	case licensing.StateFree:
		if e.Limits.Reason == "expired" {
			msg += "; your license expired on " + e.Limits.Expires.Format("2006-01-02")
		}
	}
	msg += ". Running services are not affected. Upgrade: haco login"
	if e.Upgrade != "" {
		msg += " or " + e.Upgrade
	}
	return msg
}

func (svc *Service) limitError(kind string, have, max int, l licensing.Limits) *LimitError {
	return &LimitError{Kind: kind, Have: have, Max: max, Limits: l, Upgrade: svc.license.UpgradeURL()}
}

// countNodes reports how many nodes exist and whether id is one of them.
// Every stored node counts, online or not.
func (svc *Service) countNodes(ctx context.Context, id string) (int, bool, error) {
	nodes, err := svc.store.ListNodes(ctx)
	if err != nil {
		return 0, false, err
	}
	return len(nodes), slices.ContainsFunc(nodes, func(n model.Node) bool { return n.ID == id }), nil
}

// checkNewNode refuses a node id the cluster has no room for. It reserves
// nothing: admitNode makes the binding check when the node registers.
func (svc *Service) checkNewNode(ctx context.Context, id string) error {
	l := svc.limits()
	if l.Nodes == 0 {
		return nil
	}
	have, known, err := svc.countNodes(ctx, id)
	if err != nil || known || have < l.Nodes {
		return err
	}
	return svc.limitError("nodes", have, l.Nodes, l)
}

// admitNode runs insert if node id is already known or the cluster has room
// for another node.
func (svc *Service) admitNode(ctx context.Context, id string, insert func() error) error {
	l := svc.limits()
	if l.Nodes == 0 {
		return insert()
	}
	svc.licenseGate.mu.Lock()
	defer svc.licenseGate.mu.Unlock()
	have, known, err := svc.countNodes(ctx, id)
	if err != nil {
		return err
	}
	if !known && have >= l.Nodes {
		return svc.limitError("nodes", have, l.Nodes, l)
	}
	return insert()
}

// admitProject lets project deploy if it already exists, or if the cluster
// has room for another project. Call release when the deploy is done, so
// a failed first deploy does not hold a slot.
func (svc *Service) admitProject(ctx context.Context, project string) (release func(), err error) {
	l := svc.limits()
	if l.Projects == 0 {
		return func() {}, nil
	}
	g := &svc.licenseGate
	g.mu.Lock()
	defer g.mu.Unlock()
	existing, err := svc.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, p := range existing {
		names[p.Project] = true
	}
	for p := range g.pending {
		names[p] = true
	}
	if !names[project] && len(names) >= l.Projects {
		return nil, svc.limitError("projects", len(names), l.Projects, l)
	}
	if g.pending == nil {
		g.pending = map[string]int{}
	}
	g.pending[project]++
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.pending[project]--; g.pending[project] <= 0 {
				delete(g.pending, project)
			}
		})
	}, nil
}

// writeLimitError answers 402 if err is a LimitError and reports whether it
// did.
func writeLimitError(w http.ResponseWriter, err error) bool {
	var le *LimitError
	if !errors.As(err, &le) {
		return false
	}
	writeJSON(w, http.StatusPaymentRequired, map[string]any{
		"error": le.Error(), "limit": le.Kind, "have": le.Have, "max": le.Max,
		"plan": le.Limits.Plan, "state": le.Limits.State, "upgrade": le.Upgrade,
	})
	return true
}

// licenseUsage counts what the limits apply to.
func (svc *Service) licenseUsage(ctx context.Context) (LicenseUsage, error) {
	nodes, err := svc.store.ListNodes(ctx)
	if err != nil {
		return LicenseUsage{}, err
	}
	projects, err := svc.store.ListProjects(ctx)
	if err != nil {
		return LicenseUsage{}, err
	}
	return LicenseUsage{Nodes: len(nodes), Projects: len(projects)}, nil
}
