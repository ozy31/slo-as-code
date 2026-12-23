// Package datadog renders SLO specs as Terraform JSON for the Datadog
// provider: one metric SLO per spec SLO, plus burn-rate and error-budget
// monitors that reference it. Teams that already run Datadog get the same
// objectives and alert policy as the Prometheus rules, from the same file.
package datadog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ozy31/slo-as-code/internal/rules"
	"github.com/ozy31/slo-as-code/internal/spec"
)

// MaxLongWindow is the longest long window a Datadog burn-rate alert
// accepts. The workbook's 3d/6h ticket row is longer, so it is skipped;
// the 1d/2h row still opens a ticket for slow burns.
const MaxLongWindow = 48 * time.Hour

// ErrNoDatadogSLI means the spec has nothing to render for Datadog.
var ErrNoDatadogSLI = errors.New("no SLO has sli.datadog")

// timeframes are the SLO windows Datadog supports.
var timeframes = map[time.Duration]string{
	7 * 24 * time.Hour:  "7d",
	30 * 24 * time.Hour: "30d",
	90 * 24 * time.Hour: "90d",
}

// SLO is the datadog_service_level_objective resource.
type SLO struct {
	Name        string      `json:"name"`
	Type        string      `json:"type"`
	Description string      `json:"description,omitempty"`
	Query       Query       `json:"query"`
	Thresholds  []Threshold `json:"thresholds"`
	Tags        []string    `json:"tags"`
}

// Query is the good/total event ratio of a metric SLO.
type Query struct {
	Numerator   string `json:"numerator"`
	Denominator string `json:"denominator"`
}

// Threshold is one SLO target over a timeframe.
type Threshold struct {
	Timeframe string  `json:"timeframe"`
	Target    float64 `json:"target"`
}

// Monitor is the datadog_monitor resource of type "slo alert".
type Monitor struct {
	Name              string   `json:"name"`
	Type              string   `json:"type"`
	Query             string   `json:"query"`
	Message           string   `json:"message"`
	Tags              []string `json:"tags"`
	Priority          string   `json:"priority,omitempty"`
	RequireFullWindow bool     `json:"require_full_window"`
}

// Resources is the top-level "resource" block of a .tf.json file.
type Resources struct {
	SLOs     map[string]SLO     `json:"datadog_service_level_objective"`
	Monitors map[string]Monitor `json:"datadog_monitor,omitempty"`
}

// Render builds the Terraform JSON for every SLO in f that has a Datadog
// SLI. It fails if none has one, or if a window is not a Datadog timeframe.
func Render(f *spec.File) ([]byte, error) {
	res := Resources{SLOs: map[string]SLO{}, Monitors: map[string]Monitor{}}
	for _, s := range f.SLOs {
		if s.SLI.Datadog == nil {
			continue
		}
		tf, ok := timeframes[s.Window.Duration]
		if !ok {
			return nil, fmt.Errorf("%s/%s: window %s is not a Datadog SLO timeframe (7d, 30d or 90d)",
				f.Service, s.Name, rules.FormatDuration(s.Window.Duration))
		}
		id := tfName(f.Service + "_" + s.Name)
		tags := baseTags(f, s)
		res.SLOs[id] = SLO{
			Name:        fmt.Sprintf("%s %s", f.Service, s.Name),
			Type:        "metric",
			Description: s.Description,
			Query: Query{
				// Datadog counts good events; the spec counts bad ones.
				Numerator:   fmt.Sprintf("(%s) - (%s)", s.SLI.Datadog.Total, s.SLI.Datadog.Errors),
				Denominator: s.SLI.Datadog.Total,
			},
			Thresholds: []Threshold{{Timeframe: tf, Target: s.Objective}},
			Tags:       tags,
		}
		if s.Alerting.Disabled {
			continue
		}
		ref := fmt.Sprintf("${datadog_service_level_objective.%s.id}", id)
		for _, w := range rules.BurnRateWindows {
			sev := severity(s.Alerting, w.Class)
			if sev.Labels == nil || w.Long > MaxLongWindow {
				continue
			}
			rate := w.BurnRate(s.Window.Duration)
			long, short := window(w.Long), window(w.Short)
			res.Monitors[fmt.Sprintf("%s_%s_%s", id, w.Class, long)] = Monitor{
				Name: fmt.Sprintf("%s %s SLO burn rate %s (%s/%s)", f.Service, s.Name, w.Class, long, short),
				Type: "slo alert",
				Query: fmt.Sprintf(`burn_rate("%s").over("%s").long_window("%s").short_window("%s") > %s`,
					ref, tf, long, short, trim(rate)),
				Message: message(f, s, fmt.Sprintf(
					"Burning the error budget %sx faster than sustainable over %s and %s: %.4g%% of the %s budget would be gone within %s.",
					trim(rate), long, short, w.BudgetFraction*100, tf, long)),
				Tags:     withSeverity(tags, s.Alerting, sev, w.Class),
				Priority: priority(w.Class),
			}
		}
		if sev := s.Alerting.Exhausted; sev.Labels != nil {
			res.Monitors[id+"_exhausted"] = Monitor{
				Name:    fmt.Sprintf("%s %s SLO error budget exhausted", f.Service, s.Name),
				Type:    "slo alert",
				Query:   fmt.Sprintf(`error_budget("%s").over("%s") > 100`, ref, tf),
				Message: message(f, s, "The whole error budget for the window is spent: the SLO is missed. Prioritise reliability work over new releases until it recovers."),
				Tags:    withSeverity(tags, s.Alerting, sev, "exhausted"),
			}
		}
	}
	if len(res.SLOs) == 0 {
		return nil, fmt.Errorf("%s: %w", f.Service, ErrNoDatadogSLI)
	}
	if len(res.Monitors) == 0 {
		res.Monitors = nil
	}
	// No HTML escaping: queries contain ">" and messages may contain "&".
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]any{"resource": res}); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

func severity(a spec.Alerting, class string) spec.Severity {
	if class == "page" {
		return a.Page
	}
	return a.Ticket
}

func priority(class string) string {
	if class == "page" {
		return "1"
	}
	return "3"
}

// baseTags turns the spec's labels into Datadog tags. Notification routing
// can then key on team:, service: and severity: without touching monitors.
func baseTags(f *spec.File, s spec.SLO) []string {
	tags := []string{"managed-by:slogen", "service:" + f.Service, "slo:" + s.Name}
	for _, k := range slices.Sorted(maps.Keys(f.Labels)) {
		tags = append(tags, k+":"+f.Labels[k])
	}
	return tags
}

func withSeverity(base []string, a spec.Alerting, sev spec.Severity, class string) []string {
	labels := maps.Clone(a.Labels)
	if labels == nil {
		labels = map[string]string{}
	}
	maps.Copy(labels, sev.Labels)
	tags := slices.Clone(base)
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		tags = append(tags, k+":"+labels[k])
	}
	return append(tags, "slo_alert:"+class)
}

func message(f *spec.File, s spec.SLO, what string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s SLO (%.4g%% over %s).\n\n%s", f.Service, s.Name, s.Objective,
		rules.FormatDuration(s.Window.Duration), what)
	if s.Alerting.Runbook != "" {
		fmt.Fprintf(&b, "\n\nRunbook: %s", s.Alerting.Runbook)
	}
	for _, k := range slices.Sorted(maps.Keys(s.Alerting.Annotations)) {
		fmt.Fprintf(&b, "\n%s: %s", k, s.Alerting.Annotations[k])
	}
	return b.String()
}

// window writes a burn-rate window in hours or minutes ("24h", "5m"),
// the units every Datadog burn-rate example uses.
func window(d time.Duration) string {
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return fmt.Sprintf("%dm", d/time.Minute)
}

// tfName makes a Terraform resource name: letters, digits, underscores.
func tfName(s string) string {
	return strings.NewReplacer("-", "_", ".", "_").Replace(s)
}

func trim(f float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", f), "0"), ".")
}
