package builder

import (
	"fmt"
	"math"
	"time"
)

// MaxTimeout is the longest build or export timeout, the most a Pod accepts in activeDeadlineSeconds.
const MaxTimeout = math.MaxInt32 * time.Second

// ValidateTimeout checks that d is 0 or a whole number of seconds between 1s and MaxTimeout.
func ValidateTimeout(name string, d time.Duration) error {
	if d == 0 {
		return nil
	}
	if d < time.Second || d > MaxTimeout {
		return fmt.Errorf("%s must be 0 or between 1s and %s, got %s", name, MaxTimeout, d)
	}
	if d%time.Second != 0 {
		return fmt.Errorf("%s must be a whole number of seconds, got %s", name, d)
	}
	return nil
}
