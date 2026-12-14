package statussvc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func envelope(topic, payload string) modulecontract.EventEnvelope {
	return modulecontract.EventEnvelope{EventID: 7, TenantID: "default", Topic: topic,
		IdempotencyKey: "k-" + topic, Payload: json.RawMessage(payload), CreatedAt: "2026-01-01T00:00:00Z"}
}

func TestFinalMonitorEvents(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	env.mustPage(t, "second", "Second")
	env.mustComponent(t, "main", ComponentInput{Name: "First", SourceKind: "health", SourceRef: "monitor-1"})
	env.mustComponent(t, "second", ComponentInput{Name: "Second", SourceKind: "health", SourceRef: "monitor-1"})
	env.mustComponent(t, "main", ComponentInput{Name: "Other", SourceKind: "health", SourceRef: "other"})
	for _, tc := range []struct{ state, want string }{{"down", "major_outage"}, {"degraded", "degraded"}, {"up", "operational"}, {"recovered", "operational"}} {
		t.Run(tc.state, func(t *testing.T) {
			if err := env.svc.HandleEvent(ctx, envelope(TopicHealthDown, `{"monitor_id":"monitor-1","state":"`+tc.state+`"}`)); err != nil {
				t.Fatal(err)
			}
			for _, slug := range []string{"main", "second"} {
				page, err := env.svc.GetPage(ctx, slug, RoleAdmin)
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range page.Components {
					if c.SourceRef == "monitor-1" && c.State != tc.want {
						t.Fatalf("%+v", c)
					}
					if c.SourceRef == "other" && c.ObservedState != "unknown" {
						t.Fatal("unrelated component changed")
					}
				}
			}
		})
	}
}

func TestHandleEventHealthTransitions(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	h := env.mustComponent(t, "main", ComponentInput{Name: "Health", SourceKind: "health", SourceRef: "check-1"})
	m := env.mustComponent(t, "main", ComponentInput{Name: "Manual", ManualState: "operational"})

	stateOf := func(id string) Component {
		t.Helper()
		d, err := env.svc.GetPage(ctx, "main", RoleAdmin)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range d.Components {
			if c.ID == id {
				return c
			}
		}
		t.Fatalf("component %s missing", id)
		return Component{}
	}

	down := envelope(TopicHealthDown, `{"component_id":"`+h.ID+`"}`)
	for i := 0; i < 2; i++ { // repeat delivery is idempotent
		if err := env.svc.HandleEvent(ctx, down); err != nil {
			t.Fatal(err)
		}
		if c := stateOf(h.ID); c.State != "major_outage" || c.ObservedState != "major_outage" || c.ObservedAt == "" {
			t.Fatalf("after down #%d: %+v", i, c)
		}
	}
	if err := env.svc.HandleEvent(ctx, envelope(TopicHealthRecovered, `{"component_id":"`+h.ID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if c := stateOf(h.ID); c.State != "operational" {
		t.Fatalf("after recovered: %+v", c)
	}

	ignored := []modulecontract.EventEnvelope{
		envelope(TopicHealthDown, `{"component_id":"scmp_unknown"}`),
		envelope(TopicHealthDown, `not json`),
		envelope(TopicHealthDown, `{}`),
		envelope(TopicHealthDown, `{"component_id":42}`),
		envelope(TopicHealthDown, `{"component_id":"`+m.ID+`"}`),
		envelope("widgets.ping.changed", `{"component_id":"`+h.ID+`"}`),
	}
	for _, env2 := range ignored {
		if err := env.svc.HandleEvent(ctx, env2); err != nil {
			t.Fatalf("event %s %s must be ignored without error: %v", env2.Topic, env2.Payload, err)
		}
	}
	if c := stateOf(h.ID); c.State != "operational" {
		t.Fatalf("other topic must not persist: %+v", c)
	}
	if c := stateOf(m.ID); c.State != "operational" || c.ObservedState != "unknown" {
		t.Fatalf("manual component must be untouched: %+v", c)
	}
	env.runtime.mu.Lock()
	delivered := len(env.runtime.delivered)
	last := env.runtime.delivered[delivered-1]
	env.runtime.mu.Unlock()
	if delivered != 3+len(ignored) || last.Topic != "widgets.ping.changed" || last.EventID != 7 {
		t.Fatalf("every event must be forwarded: %d, last %+v", delivered, last)
	}
}

func TestHandleEventForwardingErrors(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	h := env.mustComponent(t, "main", ComponentInput{Name: "Health", SourceKind: "health"})

	boom := errors.New("deliver failed")
	env.runtime.deliverErr = boom
	if err := env.svc.HandleEvent(ctx, envelope("status.other", `{}`)); !errors.Is(err, boom) {
		t.Fatalf("deliver error must propagate: %v", err)
	}

	noRuntime := env.withService(t, func(c *Config) { c.Runtime = nil })
	err := noRuntime.HandleEvent(ctx, envelope(TopicHealthDown, `{"component_id":"`+h.ID+`"}`))
	wantErr(t, err, ErrModuleUnavailable)
	d, gerr := env.svc.GetPage(ctx, "main", "operator")
	if gerr != nil || d.Components[0].State != "major_outage" {
		t.Fatalf("persistence must happen before forwarding: %+v %v", d.Components, gerr)
	}

	if cerr := env.st.Close(); cerr != nil {
		t.Fatal(cerr)
	}
	err = env.svc.HandleEvent(ctx, envelope(TopicHealthRecovered, `{"component_id":"`+h.ID+`"}`))
	if err == nil || errors.Is(err, ErrModuleUnavailable) || errors.Is(err, boom) {
		t.Fatalf("store failure must be returned for retry: %v", err)
	}
}
