package statussvc

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestContainsForbiddenReference(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"Database cluster", false},
		{"Maintenance window 10:30", false},
		{"Maintenance 10:30-11:00", false},
		{"Release 1.2.3 rolled out", false},
		{"cafe:beef:dead", false},
		{"", false},
		{"see https://example.com", true},
		{"ftp://files.invalid", true},
		{"host 192.0.2.10 down", true},
		{"backend 198.51.100.7:8443", true},
		{"node 203.0.113.5.", true},
		{"padded 192.000.002.001", true},
		{"node 2001:db8::1 down", true},
		{"node [2001:db8::2]:443 down", true},
		{"node [2001:db8:0:0:0:0:0:3]:443", true},
		{"link fe80::1%eth0", true},
		{"mapped ::ffff:192.0.2.1", true},
		{"trailing 2001:db8::5: oops", true},
		{"unclosed [2001:db8::9", true},
		{"octet 203.0.113.256", false},
		{"version 192.0.2.4a", false},
		{"long 1203.0.113.1", false},
		{"empty 1..1.1", false},
	}
	for _, tc := range cases {
		if got := ContainsForbiddenReference(tc.in); got != tc.want {
			t.Errorf("ContainsForbiddenReference(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestPageValidation(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	cases := []struct {
		name string
		in   PageInput
		ok   bool
	}{
		{"valid", PageInput{Slug: "public-1", Title: "Public"}, true},
		{"title 80", PageInput{Slug: "t80", Title: strings.Repeat("é", 80)}, true},
		{"title 81", PageInput{Slug: "t81", Title: strings.Repeat("a", 81)}, false},
		{"title blank", PageInput{Slug: "blank", Title: "   "}, false},
		{"title url", PageInput{Slug: "url", Title: "see https://example.com"}, false},
		{"title ipv4", PageInput{Slug: "ipv4", Title: "host 192.0.2.1"}, false},
		{"title ipv6", PageInput{Slug: "ipv6", Title: "host 2001:db8::1"}, false},
		{"title bracketed ipv6", PageInput{Slug: "ipv6b", Title: "host [2001:db8::1]"}, false},
		{"title time ok", PageInput{Slug: "time", Title: "Window 10:30"}, true},
		{"title bad utf8", PageInput{Slug: "utf", Title: "bad \xff"}, false},
		{"slug short", PageInput{Slug: "a", Title: "Ok"}, false},
		{"slug upper", PageInput{Slug: "Public", Title: "Ok"}, false},
		{"slug leading hyphen", PageInput{Slug: "-pub", Title: "Ok"}, false},
		{"slug too long", PageInput{Slug: strings.Repeat("a", 49), Title: "Ok"}, false},
		{"slug max", PageInput{Slug: strings.Repeat("b", 48), Title: "Ok"}, true},
	}
	for _, tc := range cases {
		_, err := env.svc.CreatePage(ctx, testActor, tc.in)
		if tc.ok && err != nil {
			t.Errorf("%s: unexpected error %v", tc.name, err)
		}
		if !tc.ok && !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: want ErrInvalidInput, got %v", tc.name, err)
		}
		if err != nil && strings.Contains(err.Error(), tc.in.Title) && strings.TrimSpace(tc.in.Title) != "" {
			t.Errorf("%s: error echoes input: %v", tc.name, err)
		}
	}
	if _, err := env.svc.UpdatePage(ctx, testActor, "public-1", PagePatch{Title: strPtr("x 203.0.113.9")}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("update with ip: %v", err)
	}
}

func TestComponentValidation(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	cases := []struct {
		name string
		in   ComponentInput
		ok   bool
	}{
		{"manual default", ComponentInput{Name: "API"}, true},
		{"manual state", ComponentInput{Name: "API", ManualState: "maintenance"}, true},
		{"manual with ref", ComponentInput{Name: "API", SourceRef: "tile-1"}, false},
		{"bad kind", ComponentInput{Name: "API", SourceKind: "probe"}, false},
		{"bad manual state", ComponentInput{Name: "API", ManualState: "down"}, false},
		{"widget without ref", ComponentInput{Name: "API", SourceKind: "widget"}, false},
		{"widget bad ref", ComponentInput{Name: "API", SourceKind: "widget", SourceRef: "Tile_1"}, false},
		{"widget ok", ComponentInput{Name: "API", SourceKind: "widget", SourceRef: "tile-1"}, true},
		{"health empty ref", ComponentInput{Name: "API", SourceKind: "health"}, true},
		{"health ref", ComponentInput{Name: "API", SourceKind: "health", SourceRef: "check:web.1"}, true},
		{"health ref too long", ComponentInput{Name: "API", SourceKind: "health", SourceRef: strings.Repeat("a", 65)}, false},
		{"health ref bad chars", ComponentInput{Name: "API", SourceKind: "health", SourceRef: "a b"}, false},
		{"name 81", ComponentInput{Name: strings.Repeat("n", 81)}, false},
		{"name ip", ComponentInput{Name: "db 198.51.100.4"}, false},
		{"name url", ComponentInput{Name: "http://example.com"}, false},
	}
	for _, tc := range cases {
		_, err := env.svc.CreateComponent(ctx, testActor, "main", tc.in)
		if tc.ok && err != nil {
			t.Errorf("%s: unexpected error %v", tc.name, err)
		}
		if !tc.ok && !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: want ErrInvalidInput, got %v", tc.name, err)
		}
	}
	c := env.mustComponent(t, "main", ComponentInput{Name: "Patchable"})
	patches := map[string]ComponentPatch{
		"name":         {Name: strPtr("")},
		"kind":         {SourceKind: strPtr("nope")},
		"widget noref": {SourceKind: strPtr("widget")},
		"manual ref":   {SourceRef: strPtr("tile-9")},
		"state":        {ManualState: strPtr("on-fire")},
	}
	for name, p := range patches {
		if _, err := env.svc.UpdateComponent(ctx, testActor, "main", c.ID, p); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("patch %s: want ErrInvalidInput, got %v", name, err)
		}
	}
}

func TestIncidentValidation(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	cases := []struct {
		name string
		in   IncidentInput
		ok   bool
	}{
		{"valid", IncidentInput{Title: "Outage", Severity: "major"}, true},
		{"body 2000", IncidentInput{Title: "Outage", Body: strings.Repeat("ü", 2000), Severity: "minor"}, true},
		{"body 2001", IncidentInput{Title: "Outage", Body: strings.Repeat("b", 2001), Severity: "minor"}, false},
		{"body url", IncidentInput{Title: "Outage", Body: "see https://example.com", Severity: "minor"}, false},
		{"body ipv6", IncidentInput{Title: "Outage", Body: "node [2001:db8::7]", Severity: "minor"}, false},
		{"body bad utf8", IncidentInput{Title: "Outage", Body: "\xfe", Severity: "minor"}, false},
		{"bad severity", IncidentInput{Title: "Outage", Severity: "critical"}, false},
		{"empty title", IncidentInput{Title: "", Severity: "minor"}, false},
		{"title 81", IncidentInput{Title: strings.Repeat("t", 81), Severity: "minor"}, false},
	}
	for _, tc := range cases {
		_, err := env.svc.CreateIncident(ctx, testActor, "main", tc.in)
		if tc.ok && err != nil {
			t.Errorf("%s: unexpected error %v", tc.name, err)
		}
		if !tc.ok && !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: want ErrInvalidInput, got %v", tc.name, err)
		}
	}
	inc, err := env.svc.CreateIncident(ctx, testActor, "main", IncidentInput{Title: "Patch me", Severity: "minor"})
	if err != nil {
		t.Fatal(err)
	}
	patches := map[string]IncidentPatch{
		"title":    {Title: strPtr("x://y")},
		"body":     {Body: strPtr("ip 192.0.2.55")},
		"severity": {Severity: strPtr("huge")},
		"state":    {State: strPtr("closed")},
	}
	for name, p := range patches {
		if _, err := env.svc.UpdateIncident(ctx, testActor, "main", inc.ID, p); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("patch %s: want ErrInvalidInput, got %v", name, err)
		}
	}
}

func TestActorRequired(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	errs := []error{}
	_, err := env.svc.CreatePage(ctx, " ", PageInput{Slug: "other", Title: "Other"})
	errs = append(errs, err)
	_, err = env.svc.UpdatePage(ctx, "", "main", PagePatch{})
	errs = append(errs, err)
	errs = append(errs, env.svc.DeletePage(ctx, "", "main"))
	_, err = env.svc.CreateComponent(ctx, "", "main", ComponentInput{Name: "A"})
	errs = append(errs, err)
	_, err = env.svc.UpdateComponent(ctx, "", "main", "x", ComponentPatch{})
	errs = append(errs, err)
	errs = append(errs, env.svc.DeleteComponent(ctx, "", "main", "x"))
	_, err = env.svc.CreateIncident(ctx, "", "main", IncidentInput{Title: "A", Severity: "minor"})
	errs = append(errs, err)
	_, err = env.svc.UpdateIncident(ctx, "", "main", "x", IncidentPatch{})
	errs = append(errs, err)
	for i, e := range errs {
		if !errors.Is(e, ErrInvalidInput) {
			t.Errorf("call %d: want ErrInvalidInput, got %v", i, e)
		}
	}
}
