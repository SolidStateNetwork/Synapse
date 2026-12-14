package store

import (
	"context"
	"time"
)

// HealthDay is a UTC calendar bucket. Nil distinguishes no data from downtime.
type HealthDay struct {
	Date  string   `json:"date"`
	Ratio *float64 `json:"ratio"`
}

// HealthDailyAvailability returns today and the preceding 29 UTC days, oldest
// first, and sample-weighted availability through now (inclusive). Degraded TLS
// samples count as available, consistently with HealthAvailability.
func (s *Store) HealthDailyAvailability(ctx context.Context, id string, now time.Time) ([]HealthDay, *float64, error) {
	now = now.UTC()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -29)
	days := make([]HealthDay, 30)
	for i := range days {
		days[i].Date = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT date(ts), count(*), sum(CASE WHEN state='down' THEN 0 ELSE 1 END) FROM health_probe_samples WHERE monitor_id=? AND julianday(ts)>=julianday(?) AND julianday(ts)<=julianday(?) GROUP BY date(ts) ORDER BY date(ts)`, id, start.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var total, available int64
	for rows.Next() {
		var date string
		var count, up int64
		if err := rows.Scan(&date, &count, &up); err != nil {
			return nil, nil, err
		}
		for i := range days {
			if days[i].Date == date {
				ratio := float64(up) / float64(count)
				days[i].Ratio = &ratio
				break
			}
		}
		total += count
		available += up
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if total == 0 {
		return days, nil, nil
	}
	ratio := float64(available) / float64(total)
	return days, &ratio, nil
}
