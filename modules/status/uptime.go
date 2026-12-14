package status

import (
	"errors"
	"math"
	"time"
)

// UptimeDay is an allowlisted UTC date and nullable sample availability ratio.
type UptimeDay struct {
	Date  string   `json:"date"`
	Ratio *float64 `json:"ratio"`
}

func validateUptime(days []UptimeDay, ratio *float64) error {
	if len(days) == 0 {
		if ratio != nil {
			return errors.New("uptime ratio requires buckets")
		}
		return nil
	}
	if len(days) != 30 {
		return errors.New("uptime requires 30 UTC buckets")
	}
	if !validRatio(ratio) {
		return errors.New("invalid uptime ratio")
	}
	var previous time.Time
	for _, day := range days {
		date, err := time.Parse(time.DateOnly, day.Date)
		if err != nil || date.Format(time.DateOnly) != day.Date {
			return errors.New("invalid uptime date")
		}
		if !previous.IsZero() && !date.Equal(previous.AddDate(0, 0, 1)) {
			return errors.New("uptime dates must be consecutive")
		}
		if !validRatio(day.Ratio) {
			return errors.New("invalid daily uptime ratio")
		}
		previous = date
	}
	return nil
}

func validRatio(ratio *float64) bool {
	return ratio == nil || (!math.IsNaN(*ratio) && !math.IsInf(*ratio, 0) && *ratio >= 0 && *ratio <= 1)
}
