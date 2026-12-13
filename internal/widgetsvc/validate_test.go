package widgetsvc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func baseInput() ItemInput {
	return ItemInput{ID: "grafana", Title: "Grafana", URL: "https://grafana.example.com/"}
}

func TestBuildRecordRejectsInvalidInput(t *testing.T) {
	longURL := "https://example.com/" + strings.Repeat("a", 2049-len("https://example.com/"))
	cases := map[string]func(*ItemInput){
		"empty id":            func(in *ItemInput) { in.ID = "" },
		"short id":            func(in *ItemInput) { in.ID = "a" },
		"uppercase id":        func(in *ItemInput) { in.ID = "Grafana" },
		"leading dash id":     func(in *ItemInput) { in.ID = "-grafana" },
		"underscore id":       func(in *ItemInput) { in.ID = "gra_fana" },
		"long id":             func(in *ItemInput) { in.ID = strings.Repeat("a", 49) },
		"empty title":         func(in *ItemInput) { in.Title = "" },
		"blank title":         func(in *ItemInput) { in.Title = "   " },
		"long title":          func(in *ItemInput) { in.Title = strings.Repeat("x", 81) },
		"control title":       func(in *ItemInput) { in.Title = "a\x01b" },
		"invalid utf8 title":  func(in *ItemInput) { in.Title = "a\xffb" },
		"empty url":           func(in *ItemInput) { in.URL = "" },
		"ftp url":             func(in *ItemInput) { in.URL = "ftp://example.com/file" },
		"javascript url":      func(in *ItemInput) { in.URL = "javascript:alert(1)" },
		"opaque url":          func(in *ItemInput) { in.URL = "http:example.com" },
		"relative url":        func(in *ItemInput) { in.URL = "//example.com/x" },
		"bare host":           func(in *ItemInput) { in.URL = "example.com" },
		"no host":             func(in *ItemInput) { in.URL = "http:///path" },
		"dot host":            func(in *ItemInput) { in.URL = "http://./" },
		"bad escape":          func(in *ItemInput) { in.URL = "http://%zz/" },
		"userinfo password":   func(in *ItemInput) { in.URL = "https://user:pw@example.com/" },
		"userinfo user":       func(in *ItemInput) { in.URL = "https://user@example.com/" },
		"too long url":        func(in *ItemInput) { in.URL = longURL },
		"metadata ip":         func(in *ItemInput) { in.URL = "http://169.254.169.254/latest/meta-data" },
		"metadata ip dot":     func(in *ItemInput) { in.URL = "http://169.254.169.254./" },
		"unspecified v4":      func(in *ItemInput) { in.URL = "http://0.0.0.0:8080/" },
		"zero network v4":     func(in *ItemInput) { in.URL = "http://0.1.2.3/" },
		"unspecified v6":      func(in *ItemInput) { in.URL = "http://[::]/" },
		"link-local v6":       func(in *ItemInput) { in.URL = "http://[fe80::1]/" },
		"link-local v6 zone":  func(in *ItemInput) { in.URL = "http://[fe80::1%25eth0]/" },
		"mapped metadata":     func(in *ItemInput) { in.URL = "http://[::ffff:169.254.169.254]/" },
		"mapped metadata hex": func(in *ItemInput) { in.URL = "http://[::ffff:a9fe:a9fe]/" },
		"multicast v4":        func(in *ItemInput) { in.URL = "http://224.0.0.1/" },
		"multicast v6":        func(in *ItemInput) { in.URL = "http://[ff02::1]/" },
		"decimal ip host":     func(in *ItemInput) { in.URL = "http://2852039166/" },
		"hex ip host":         func(in *ItemInput) { in.URL = "http://0xa9.0xfe.0xa9.0xfe/" },
		"bad icon url":        func(in *ItemInput) { in.Icon = "https://x" },
		"uppercase icon":      func(in *ItemInput) { in.Icon = "Grafana" },
		"long icon":           func(in *ItemInput) { in.Icon = strings.Repeat("a", 33) },
		"long category":       func(in *ItemInput) { in.Category = strings.Repeat("c", 41) },
		"control category":    func(in *ItemInput) { in.Category = "a\nb" },
		"sort too high":       func(in *ItemInput) { in.SortOrder = 1001 },
		"sort too low":        func(in *ItemInput) { in.SortOrder = -1001 },
		"bad open mode":       func(in *ItemInput) { in.OpenMode = "popup" },
		"bad auth hint":       func(in *ItemInput) { in.AuthHint = "basic" },
		"root role":           func(in *ItemInput) { in.Roles = []string{"root"} },
		"mixed roles":         func(in *ItemInput) { in.Roles = []string{"admin", "ROOT"} },
		"bad check kind":      func(in *ItemInput) { in.StatusCheck = &StatusCheckInput{Kind: "ping"} },
		"ftp check url": func(in *ItemInput) {
			in.StatusCheck = &StatusCheckInput{Kind: "http", URL: "ftp://example.com/"}
		},
		"metadata check url": func(in *ItemInput) {
			in.StatusCheck = &StatusCheckInput{Kind: "api", URL: "http://169.254.169.254/"}
		},
		"status too low":    func(in *ItemInput) { in.StatusCheck = &StatusCheckInput{Kind: "http", ExpectedStatus: 99} },
		"status too high":   func(in *ItemInput) { in.StatusCheck = &StatusCheckInput{Kind: "http", ExpectedStatus: 600} },
		"timeout too low":   func(in *ItemInput) { in.StatusCheck = &StatusCheckInput{Kind: "http", TimeoutMS: 999} },
		"timeout too high":  func(in *ItemInput) { in.StatusCheck = &StatusCheckInput{Kind: "http", TimeoutMS: 10001} },
		"interval too low":  func(in *ItemInput) { in.StatusCheck = &StatusCheckInput{Kind: "http", IntervalS: 14} },
		"interval too high": func(in *ItemInput) { in.StatusCheck = &StatusCheckInput{Kind: "http", IntervalS: 3601} },
		"negative timeout":  func(in *ItemInput) { in.StatusCheck = &StatusCheckInput{Kind: "http", TimeoutMS: -1} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := baseInput()
			mutate(&in)
			_, err := buildRecord(in)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			msg := err.Error()
			if strings.Contains(msg, "://") || strings.Contains(msg, "169.254") || strings.Contains(msg, "example.com") {
				t.Fatalf("error echoes URL: %q", msg)
			}
		})
	}
}

func TestBuildRecordAppliesDefaults(t *testing.T) {
	rec, err := buildRecord(ItemInput{ID: " grafana ", Title: "  Grafana  ", URL: " https://grafana.example.com/ "})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if rec.ID != "grafana" || rec.Title != "Grafana" || rec.URL != "https://grafana.example.com/" {
		t.Fatalf("trimming failed: %+v", rec)
	}
	if rec.OpenMode != "new_tab" || rec.AuthHint != "none" || rec.TenantID != "default" {
		t.Fatalf("defaults missing: %+v", rec)
	}
	if rec.Roles == nil || len(rec.Roles) != 0 {
		t.Fatalf("roles should be empty non-nil: %#v", rec.Roles)
	}
	if rec.CheckKind != "none" || rec.CheckURL != "" || rec.CheckExpectedStatus != 200 ||
		rec.CheckTimeoutMS != 3000 || rec.CheckIntervalS != 60 {
		t.Fatalf("check defaults wrong: %+v", rec)
	}
}

func TestBuildRecordValidVariants(t *testing.T) {
	cases := map[string]struct{ in ItemInput }{
		"http check defaults to tile url": {
			in: ItemInput{ID: "ab", Title: "AB", URL: "http://127.0.0.1:8080/", StatusCheck: &StatusCheckInput{Kind: "http"}},
		},
		"api check explicit values": {
			in: ItemInput{ID: "api-1", Title: "API", URL: "https://example.com/",
				StatusCheck: &StatusCheckInput{Kind: "api", URL: "https://example.com/healthz", ExpectedStatus: 204, TimeoutMS: 10000, IntervalS: 3600}},
		},
		"kind none ignores url": {
			in: ItemInput{ID: "none-1", Title: "N", URL: "http://198.51.100.7/",
				StatusCheck: &StatusCheckInput{Kind: "none", URL: "http://203.0.113.5/", TimeoutMS: 99999}},
		},
		"empty kind is none": {
			in: ItemInput{ID: "none-2", Title: "N", URL: "http://[::1]:9000/", StatusCheck: &StatusCheckInput{}},
		},
		"max url length and unicode title": {
			in: ItemInput{ID: "long-1", Title: strings.Repeat("ä", 80), Category: strings.Repeat("k", 40),
				URL:  "https://example.com/" + strings.Repeat("a", 2048-len("https://example.com/")),
				Icon: "server-1", SortOrder: -1000, OpenMode: "same_tab", AuthHint: "sso"},
		},
		"roles dedup and sort": {
			in: ItemInput{ID: "roles-1", Title: "R", URL: "https://example.com./", Roles: []string{"operator", "admin", " operator "}},
		},
		"bounds accepted": {
			in: ItemInput{ID: "bounds", Title: "B", URL: "http://192.0.2.1/", SortOrder: 1000, AuthHint: "vpn",
				StatusCheck: &StatusCheckInput{Kind: "http", ExpectedStatus: 100, TimeoutMS: 1000, IntervalS: 15}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec, err := buildRecord(tc.in)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			switch name {
			case "http check defaults to tile url":
				if rec.CheckKind != "http" || rec.CheckURL != rec.URL || rec.CheckTimeoutMS != 3000 || rec.CheckIntervalS != 60 || rec.CheckExpectedStatus != 200 {
					t.Fatalf("got %+v", rec)
				}
			case "api check explicit values":
				if rec.CheckURL != "https://example.com/healthz" || rec.CheckExpectedStatus != 204 || rec.CheckTimeoutMS != 10000 || rec.CheckIntervalS != 3600 {
					t.Fatalf("got %+v", rec)
				}
			case "kind none ignores url", "empty kind is none":
				if rec.CheckKind != "none" || rec.CheckURL != "" || rec.CheckTimeoutMS != 3000 {
					t.Fatalf("got %+v", rec)
				}
			case "roles dedup and sort":
				if !slices.Equal(rec.Roles, []string{"admin", "operator"}) {
					t.Fatalf("roles %v", rec.Roles)
				}
			case "max url length and unicode title":
				if rec.OpenMode != "same_tab" || rec.AuthHint != "sso" || rec.Icon != "server-1" {
					t.Fatalf("got %+v", rec)
				}
			}
		})
	}
}

func TestCreateValidationErrorIsWrapped(t *testing.T) {
	e := newEnv(t)
	in := baseInput()
	in.URL = "http://169.254.169.254/"
	_, err := e.svc.Create(context.Background(), "tester", in)
	if !errors.Is(err, ErrInvalidInput) || !strings.HasPrefix(err.Error(), "widgets: invalid input: ") {
		t.Fatalf("got %v", err)
	}
}
