package rules

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ozy31/slo-as-code/internal/spec"
)

// Explain writes a human-readable summary of what an SLO allows and when
// its alerts fire, so a team can sanity-check the numbers before shipping.
func Explain(w io.Writer, f *spec.File) error {
	for _, s := range f.SLOs {
		budget := s.ErrorBudget()
		allowed := time.Duration(float64(s.Window.Duration) * budget).Round(time.Second)
		fmt.Fprintf(w, "%s / %s: %.4g%% over %s\n", f.Service, s.Name, s.Objective, FormatDuration(s.Window.Duration))
		fmt.Fprintf(w, "  error budget: %.4g%% of events, or %s of full downtime per window\n\n", budget*100, allowed)

		lowRate := false
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  class\twindows\tburn rate\terror ratio >\tbudget gone in")
		for _, b := range BurnRateWindows {
			rate := b.BurnRate(s.Window.Duration)
			exhaust := time.Duration(float64(s.Window.Duration) / rate).Round(time.Hour)
			configured := (b.Class == "page" && s.Alerting.Page.Labels != nil) ||
				(b.Class == "ticket" && s.Alerting.Ticket.Labels != nil)
			class := b.Class
			if s.Alerting.Disabled || !configured {
				class += " (off)"
			}
			note := ""
			// The workbook's slowest row is exactly 1x at 30d (0.93x at 28d) by design;
			// well below that the alert fires for a service that will meet its objective.
			if rate < 0.9 && !strings.HasSuffix(class, "(off)") {
				note = "\tbelow 1x: fires while on track"
				lowRate = true
			}
			fmt.Fprintf(tw, "  %s\t%s/%s\t%.4gx\t%.4g%%\t%s%s\n", class,
				FormatDuration(b.Long), FormatDuration(b.Short), rate, rate*budget*100, humanDays(exhaust), note)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		if lowRate {
			// The workbook table is tuned for ~30 days. On short windows the slow rows
			// would page or ticket for a service that spends its budget slower than
			// sustainable, i.e. one that will meet its objective.
			fmt.Fprintf(w, "  warning: a %s window makes some alerts fire below a 1x burn rate; use a 28-30d window or disable that class\n",
				FormatDuration(s.Window.Duration))
		}
		fmt.Fprintln(w)
	}
	return nil
}

func humanDays(d time.Duration) string {
	days := d.Hours() / 24
	if days < 2 {
		return fmt.Sprintf("%.0fh", d.Hours())
	}
	return fmt.Sprintf("%.1fd", days)
}
