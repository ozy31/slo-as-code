package rules

import (
	"time"

	"github.com/ozy31/slo-as-code/internal/spec"
	"strings"
	"testing"
)

func TestExplainCheckout(t *testing.T) {
	var b strings.Builder
	if err := Explain(&b, load(t, "../../examples/checkout.yaml")); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"checkout / availability: 99.9% over 30d",
		"43m12s of full downtime", // 0.1% of 30 days
		"14.4x", "1.44%", "2.1d",  // 2% of the budget per hour -> gone in 50 hours
		"checkout / latency: 99% over 30d",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("explain output missing %q:\n%s", want, out)
		}
	}
}

func TestExplainMarksUnconfiguredClasses(t *testing.T) {
	var b strings.Builder
	if err := Explain(&b, load(t, "../../examples/batch-ingest.yaml")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "page (off)") {
		t.Errorf("batch-ingest has no page alert, output:\n%s", b.String())
	}
}

func TestExplainWarnsWhenAlertsFireBelowOneX(t *testing.T) {
	sev := spec.Severity{Labels: map[string]string{"severity": "warning"}}
	f := &spec.File{Service: "weekly", SLOs: []spec.SLO{{
		Name: "availability", Objective: 99.5,
		Window:   spec.Duration{Duration: 7 * 24 * time.Hour},
		Alerting: spec.Alerting{Page: sev, Ticket: sev},
	}}}
	var b strings.Builder
	if err := Explain(&b, f); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "below 1x: fires while on track") || !strings.Contains(b.String(), "warning: a 7d window") {
		t.Fatalf("no low burn-rate warning:\n%s", b.String())
	}

	f.SLOs[0].Window.Duration = 30 * 24 * time.Hour
	b.Reset()
	if err := Explain(&b, f); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "warning:") {
		t.Fatalf("30d window should not warn:\n%s", b.String())
	}
}
