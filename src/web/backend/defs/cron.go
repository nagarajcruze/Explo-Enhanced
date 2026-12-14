package defs

import "fmt"

// Cron turns the schedule editor's fields into a cron line: day -2 = never (""), -1 = every
// day, 0–6 = Sunday–Saturday, 100 = the 1st of each month.
func Cron(day, hour, minute int) (string, error) {
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return "", fmt.Errorf("invalid time %d:%d", hour, minute)
	}
	switch {
	case day == -2:
		return "", nil
	case day == -1:
		return fmt.Sprintf("%d %d * * *", minute, hour), nil
	case day >= 0 && day <= 6:
		return fmt.Sprintf("%d %d * * %d", minute, hour, day), nil
	case day == 100:
		return fmt.Sprintf("%d %d 1 * *", minute, hour), nil
	}
	return "", fmt.Errorf("invalid day %d", day)
}
