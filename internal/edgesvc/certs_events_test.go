package edgesvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func TestCertificatesEvaluateRenewAndConsumeEnvelope(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Upsert certificate due for renewal (env.now is 2026-12-25T08:30:00Z).
	c, err := env.svc.UpsertCertificate(ctx, CertificateUpsertInput{
		ID: "cert-1", ProjectID: "proj-1", Domain: "app.example.test",
		MonitorID: "mon-1", NotAfter: "2027-01-10T00:00:00Z", AutoRenew: true, Actor: "admin",
	})
	if err != nil || c.State == "" {
		t.Fatalf("UpsertCertificate = %+v %v", c, err)
	}

	// Evaluate updates state via real modules/edge.
	evalResp, err := env.svc.EvaluateCertificates(ctx, 30, 7, "admin")
	if err != nil || evalResp.Summary.Total != 1 || evalResp.Summary.RenewalDue != 1 {
		t.Fatalf("EvaluateCertificates = %+v %v", evalResp, err)
	}
	got, err := env.svc.GetCertificate(ctx, "cert-1")
	if err != nil || got.State != "renewal_due" || !got.RenewRecommended {
		t.Fatalf("GetCertificate after eval = %+v %v", got, err)
	}
	list, err := env.svc.ListCertificates(ctx, "proj-1", "renewal_due", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListCertificates = %+v %v", list, err)
	}

	// Renewal rejects expired or invalid expiry.
	if _, err := env.svc.RecordCertificateRenewal(ctx, "cert-1", "not-a-date", "admin"); !errors.Is(err, ErrValidationFailed) {
		t.Fatalf("invalid renewal = %v, want ErrValidationFailed", err)
	}
	if _, err := env.svc.RecordCertificateRenewal(ctx, "cert-1", "2026-01-01T00:00:00Z", "admin"); !errors.Is(err, ErrValidationFailed) {
		t.Fatalf("expired renewal = %v, want ErrValidationFailed", err)
	}

	// Valid renewal commits atomically and emits edge.cert.renewed.
	renewed, err := env.svc.RecordCertificateRenewal(ctx, "cert-1", "2027-06-01T00:00:00Z", "admin")
	if err != nil || renewed.State != "healthy" || renewed.RenewRecommended {
		t.Fatalf("RecordCertificateRenewal = %+v %v", renewed, err)
	}
	var evCount int
	if err := env.store.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, TopicEdgeCertRenewed).Scan(&evCount); err != nil || evCount != 1 {
		t.Fatalf("expected 1 cert renewed event, got %d (%v)", evCount, err)
	}

	// Loop guard ignores edge.* topics.
	if err := env.svc.ConsumeEnvelope(ctx, modulecontract.EventEnvelope{
		Topic: TopicEdgeCertRenewed, Payload: json.RawMessage(`{invalid`),
	}); err != nil {
		t.Fatalf("loop guard returned err: %v", err)
	}
	// Ignores unrelated topic.
	if err := env.svc.ConsumeEnvelope(ctx, modulecontract.EventEnvelope{
		Topic: "other.topic", Payload: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("unrelated topic returned err: %v", err)
	}
	// Ignores malformed payload without blocking queue.
	if err := env.svc.ConsumeEnvelope(ctx, modulecontract.EventEnvelope{
		Topic: TopicHealthCertExpiring, Payload: json.RawMessage(`{bad json`),
	}); err != nil {
		t.Fatalf("malformed payload returned err: %v", err)
	}

	// Creates cert from health.cert.expiring event (module online).
	payload, _ := json.Marshal(map[string]any{
		"monitor_id": "mon-new-1",
		"name":       "api.example.test",
		"days_left":  5,
		"threshold":  14,
		"not_after":  "2026-12-30T00:00:00Z",
	})
	if err := env.svc.ConsumeEnvelope(ctx, modulecontract.EventEnvelope{
		Topic: TopicHealthCertExpiring, Payload: payload,
	}); err != nil {
		t.Fatalf("ConsumeEnvelope online: %v", err)
	}
	created, err := env.store.GetEdgeCertificateByMonitorID(ctx, "mon-new-1")
	if err != nil || created.Domain != "api.example.test" || created.State != "critical" || created.Source != "health_event" {
		t.Fatalf("cert from event = %+v %v", created, err)
	}

	// Module offline fallback still classifies deterministically.
	env.caller.setOffline(true)
	if _, err := env.svc.EvaluateCertificates(ctx, 30, 7, "admin"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("offline EvaluateCertificates = %v, want ErrModuleUnavailable", err)
	}
	if _, err := env.svc.RecordCertificateRenewal(ctx, "cert-1", "2027-08-01T00:00:00Z", "admin"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("offline renewal = %v, want ErrModuleUnavailable", err)
	}
	offPayload, _ := json.Marshal(map[string]any{
		"monitor_id": "mon-off-2",
		"name":       "Internal Display Name",
		"days_left":  20,
		"threshold":  30,
		"not_after":  "2027-01-14T00:00:00Z",
	})
	if err := env.svc.ConsumeEnvelope(ctx, modulecontract.EventEnvelope{
		Topic: TopicHealthCertExpiring, Payload: offPayload,
	}); err != nil {
		t.Fatalf("ConsumeEnvelope offline: %v", err)
	}
	offCert, err := env.store.GetEdgeCertificateByMonitorID(ctx, "mon-off-2")
	if err != nil || offCert.State != "renewal_due" || offCert.Domain != "mon-off-2.monitor.internal" {
		t.Fatalf("offline cert from event = %+v %v", offCert, err)
	}

	if err := env.svc.DeleteCertificate(ctx, "cert-1", "admin"); err != nil {
		t.Fatalf("DeleteCertificate: %v", err)
	}
	if err := env.svc.DeleteCertificate(ctx, "cert-1", "admin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteCertificate = %v, want ErrNotFound", err)
	}
	rep, err := env.audit.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit verify failed: %+v %v", rep, err)
	}
}

func TestCertificateExtraEdgeCases(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	if st, _, rr := classifyCertExpiryFallback(env.now, "2027-06-01", 30, 7); st != "invalid_expiry" || !rr {
		t.Fatalf("date-only must be invalid_expiry, got %s %v", st, rr)
	}
	if st, _, rr := classifyCertExpiryFallback(env.now, "2027-06-01T00:00:00.123456789Z", 30, 7); st != "healthy" || rr {
		t.Fatalf("RFC3339Nano healthy = %s %v", st, rr)
	}
	if st, _, rr := classifyCertExpiryFallback(env.now, env.now.Format("2006-01-02T15:04:05Z"), 30, 7); st != "expired" || !rr {
		t.Fatalf("diff==0 must be expired, got %s %v", st, rr)
	}
	if st, _, rr := classifyCertExpiryFallback(env.now, env.now.Add(7*24*time.Hour+time.Hour).Format("2006-01-02T15:04:05Z"), 30, 7); st != "renewal_due" || !rr {
		t.Fatalf("7d+1h must be renewal_due, got %s %v", st, rr)
	}
	if st, _, rr := classifyCertExpiryFallback(env.now, env.now.Add(30*24*time.Hour+time.Hour).Format("2006-01-02T15:04:05Z"), 30, 7); st != "healthy" || rr {
		t.Fatalf("30d+1h must be healthy, got %s %v", st, rr)
	}
	if st, _, rr := classifyCertExpiryFallback(env.now, "garbage", 30, 7); st != "invalid_expiry" || !rr {
		t.Fatalf("invalid = %s %v", st, rr)
	}
	if st, _, rr := classifyCertExpiryFallback(env.now, "2026-01-01T00:00:00Z", 30, 7); st != "expired" || !rr {
		t.Fatalf("expired = %s %v", st, rr)
	}
	if st, _, rr := classifyCertExpiryFallback(env.now, "2026-12-27T00:00:00Z", 30, 7); st != "critical" || !rr {
		t.Fatalf("critical = %s %v", st, rr)
	}

	badInputs := []CertificateUpsertInput{
		{ID: "bad id", Domain: "a.example.test", NotAfter: "2027-06-01T00:00:00Z"},
		{ID: "c1", Domain: "a.example.test", NotAfter: "2027-06-01T00:00:00Z", Actor: "a\nb"},
		{ID: "c1", Domain: "not-fqdn", NotAfter: "2027-06-01T00:00:00Z"},
		{ID: "c1", Domain: "a.example.test", NotAfter: "2027"},
		{ID: "c1", Domain: "a.example.test", NotAfter: "2027-06-01T00:00:00Z", Source: "cron"},
	}
	for i, in := range badInputs {
		if _, err := env.svc.UpsertCertificate(ctx, in); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("case %d = %v, want ErrInvalidInput", i, err)
		}
	}
	if _, err := env.svc.GetCertificate(ctx, "bad id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetCertificate bad id = %v", err)
	}
	if err := env.svc.DeleteCertificate(ctx, "bad id", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteCertificate bad id = %v", err)
	}
	if err := env.svc.DeleteCertificate(ctx, "c1", "a\nb"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteCertificate bad actor = %v", err)
	}
	if _, err := env.svc.EvaluateCertificates(ctx, 30, 7, "a\nb"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("EvaluateCertificates bad actor = %v", err)
	}
	if _, err := env.svc.RecordCertificateRenewal(ctx, "bad id", "2027-06-01T00:00:00Z", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("renew bad id = %v", err)
	}
	if _, err := env.svc.RecordCertificateRenewal(ctx, "c1", "2027-06-01T00:00:00Z", "a\nb"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("renew bad actor = %v", err)
	}
	if _, err := env.svc.RecordCertificateRenewal(ctx, "c1", "", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("renew empty date = %v", err)
	}
	if _, err := env.svc.RecordCertificateRenewal(ctx, "missing", "2027-06-01T00:00:00Z", "admin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("renew missing = %v", err)
	}

	// ConsumeEnvelope ignores empty monitor_id and updates existing cert by monitor_id.
	if err := env.svc.ConsumeEnvelope(ctx, modulecontract.EventEnvelope{
		Topic: TopicHealthCertExpiring, Payload: json.RawMessage(`{"monitor_id":"","days_left":5}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.UpsertCertificate(ctx, CertificateUpsertInput{
		ID: "cert-upd", ProjectID: "proj-1", Domain: "upd.example.test",
		MonitorID: "mon-upd", NotAfter: "2027-06-01T00:00:00Z", AutoRenew: true, Actor: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.ConsumeEnvelope(ctx, modulecontract.EventEnvelope{
		Topic:   TopicHealthCertExpiring,
		Payload: json.RawMessage(`{"monitor_id":"mon-upd","name":"ignored","days_left":3,"threshold":7}`),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := env.svc.GetCertificate(ctx, "cert-upd")
	if err != nil || got.State != "critical" {
		t.Fatalf("updated cert from event = %+v %v", got, err)
	}
	// Date-only UpsertCertificate rejected.
	if _, err := env.svc.UpsertCertificate(ctx, CertificateUpsertInput{
		ID: "c-date", Domain: "d.example.test", NotAfter: "2027-06-01", Actor: "admin",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("date-only upsert = %v, want ErrInvalidInput", err)
	}
	// Negative warn/critical days return ErrInvalidInput.
	if _, err := env.svc.EvaluateCertificates(ctx, -1, 7, "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("negative warnDays = %v, want ErrInvalidInput", err)
	}
	if _, err := env.svc.EvaluateCertificates(ctx, 30, -1, "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("negative criticalDays = %v, want ErrInvalidInput", err)
	}
	// ConsumeEnvelope accepts unknown extra fields and clamps invalid not_after.
	if err := env.svc.ConsumeEnvelope(ctx, modulecontract.EventEnvelope{
		Topic:   TopicHealthCertExpiring,
		Payload: json.RawMessage(`{"monitor_id":"mon-extra","name":"extra.example.test","days_left":5,"not_after":"bad","future_field":"ok"}`),
	}); err != nil {
		t.Fatalf("lenient ConsumeEnvelope err = %v", err)
	}
	ext, err := env.store.GetEdgeCertificateByMonitorID(ctx, "mon-extra")
	if err != nil || ext.NotAfter != "0001-01-01T00:00:00Z" || ext.State != "expired" {
		t.Fatalf("mon-extra cert = %+v %v", ext, err)
	}
}

func TestUpsertCertificateReservedIDAndBounds(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	exp := env.now.Add(60 * 24 * time.Hour).Format(time.RFC3339)

	for _, tc := range []struct {
		name string
		in   CertificateUpsertInput
	}{
		{"reserved evaluate id", CertificateUpsertInput{ID: "evaluate", Domain: "a.example.test", NotAfter: exp}},
		{"65-char project_id", CertificateUpsertInput{ID: "c1", ProjectID: strings.Repeat("p", 65), Domain: "a.example.test", NotAfter: exp}},
		{"bad project_id slug", CertificateUpsertInput{ID: "c1", ProjectID: "../bad", Domain: "a.example.test", NotAfter: exp}},
		{"65-char monitor_id", CertificateUpsertInput{ID: "c1", MonitorID: strings.Repeat("m", 65), Domain: "a.example.test", NotAfter: exp}},
		{"control char monitor_id", CertificateUpsertInput{ID: "c1", MonitorID: "mon\n1", Domain: "a.example.test", NotAfter: exp}},
	} {
		if _, err := env.svc.UpsertCertificate(ctx, tc.in); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: err = %v, want ErrInvalidInput", tc.name, err)
		}
	}
}
