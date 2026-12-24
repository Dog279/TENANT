package main

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/model"
	"tenant/internal/route"
)

func TestRouteRaisesEffort(t *testing.T) {
	for kind, want := range map[string]bool{
		"sakana": true, "claudecode": true, "vllm": false, "openai": false, "echo": false,
	} {
		k, ok := providerKinds[kind]
		if !ok {
			t.Fatalf("no provider kind %q", kind)
		}
		if got := routeRaisesEffort(k); got != want {
			t.Errorf("routeRaisesEffort(%s) = %v, want %v", kind, got, want)
		}
	}
}

func TestRouteHookGivesASelfHostedModelNoEffortHint(t *testing.T) {
	for _, tc := range []struct{ kind, hint string }{{"sakana", "high"}, {"vllm", ""}} {
		t.Run(tc.kind, func(t *testing.T) {
			reg := model.NewEmptyRegistry()
			for _, p := range []model.Profile{
				{ID: "small", Role: model.RolePlanner, Backend: "fake", ProviderKind: "vllm", Endpoint: "http://local", ContextLength: 1000},
				{ID: "big", Role: plannerBigRole, Backend: "fake", ProviderKind: tc.kind, Endpoint: "http://big", ContextLength: 2000},
			} {
				if err := reg.Add(p); err != nil {
					t.Fatal(err)
				}
			}
			classifier := routeClassifierFunc(func(context.Context, string) (route.Signal, error) {
				return route.Signal{Label: "big", Complexity: 5}, nil
			})
			rt := &routeRuntime{
				cfg:    resolvedRouteConfig{Enabled: true, Mode: route.ModeActive, MinComplexityForBig: 4},
				engine: route.NewEngine(classifier, t.TempDir(), 10), router: model.NewRouter(reg, nil), log: slog.Default(),
			}
			obs := rt.Hook()(context.Background(), agent.RouteRequest{
				AgentID: "main", SessionID: "s", UserQuery: "hard task", Surface: agent.RouteSurfaceTUI, Active: true,
			})
			if !obs.Applied || obs.Role != plannerBigRole {
				t.Fatalf("not routed to the big role: %+v", obs)
			}
			if obs.EffortHint != tc.hint {
				t.Errorf("EffortHint = %q, want %q", obs.EffortHint, tc.hint)
			}
			tagged := slices.ContainsFunc(obs.Tags, func(s string) bool { return strings.HasPrefix(s, "route:effort=") })
			if tagged != (tc.hint != "") || (tagged && !slices.Contains(obs.Tags, "route:effort="+tc.hint)) {
				t.Errorf("tags = %v, want hint %q", obs.Tags, tc.hint)
			}
			d, ok := rt.engine.NthRecent(1)
			if !ok || d.EffortHint != tc.hint {
				t.Errorf("recorded decision hint = %q (found %v), want %q", d.EffortHint, ok, tc.hint)
			}
		})
	}
}
