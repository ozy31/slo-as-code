package datadog

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ozy31/slo-as-code/internal/spec"
)

func file(window time.Duration, alerting spec.Alerting) *spec.File {
	return &spec.File{
		Service: "booking-api",
		Labels:  map[string]string{"team": "platform"},
		SLOs: []spec.SLO{{
			Name:      "availability",
			Objective: 99.9,
			Window:    spec.Duration{Duration: window},
			SLI: spec.SLI{Datadog: &spec.DatadogSLI{
				Errors: "sum:errors{*}.as_count()",
				Total:  "sum:hits{*}.as_count()",
			}},
			Alerting: alerting,
		}},
	}
}

func decode(t *testing.T, raw []byte) Resources {
	t.Helper()
	var doc struct{ Resource Resources }
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Resource
}

func TestBurnRateMonitorsSkipWindowsLongerThan48h(t *testing.T) {
	sev := spec.Severity{Labels: map[string]string{"severity": "x"}}
	raw, err := Render(file(30*24*time.Hour, spec.Alerting{Page: sev, Ticket: sev, Exhausted: sev}))
	if err != nil {
		t.Fatal(err)
	}
	res := decode(t, raw)
	want := map[string]string{
		"booking_api_availability_page_1h":    `.long_window("1h").short_window("5m") > 14.4`,
		"booking_api_availability_page_6h":    `.long_window("6h").short_window("30m") > 6`,
		"booking_api_availability_ticket_24h": `.long_window("24h").short_window("2h") > 3`,
		"booking_api_availability_exhausted":  `error_budget("${datadog_service_level_objective.booking_api_availability.id}").over("30d") > 100`,
	}
	if len(res.Monitors) != len(want) {
		t.Fatalf("got %d monitors, want %d (3d ticket row must be skipped)", len(res.Monitors), len(want))
	}
	for id, suffix := range want {
		if !strings.HasSuffix(res.Monitors[id].Query, suffix) {
			t.Errorf("%s query = %q, want suffix %q", id, res.Monitors[id].Query, suffix)
		}
	}
	slo := res.SLOs["booking_api_availability"]
	if slo.Query.Numerator != "(sum:hits{*}.as_count()) - (sum:errors{*}.as_count())" {
		t.Errorf("numerator = %q", slo.Query.Numerator)
	}
}

func TestOnlyConfiguredClassesAndNoMonitorsWhenDisabled(t *testing.T) {
	raw, err := Render(file(7*24*time.Hour, spec.Alerting{Ticket: spec.Severity{Labels: map[string]string{"severity": "warning"}}}))
	if err != nil {
		t.Fatal(err)
	}
	res := decode(t, raw)
	if len(res.Monitors) != 1 {
		t.Fatalf("want only the 24h ticket monitor, got %v", res.Monitors)
	}
	for _, m := range res.Monitors {
		if !strings.Contains(m.Query, `.over("7d")`) {
			t.Errorf("query %q does not use the 7d timeframe", m.Query)
		}
	}

	raw, err = Render(file(30*24*time.Hour, spec.Alerting{Disabled: true, Page: spec.Severity{Labels: map[string]string{"a": "b"}}}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "datadog_monitor") {
		t.Error("alerting.disabled must not produce monitors")
	}
}

func TestRejectsUnsupportedTimeframe(t *testing.T) {
	_, err := Render(file(28*24*time.Hour, spec.Alerting{}))
	if err == nil || !strings.Contains(err.Error(), "not a Datadog SLO timeframe") {
		t.Fatalf("want a timeframe error, got %v", err)
	}
}
