package auroraboot

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kairos-io/kairos/auroraboot/pkg/builder"
	"github.com/kairos-io/kairos/auroraboot/pkg/store"
)

// errBuildTimedOut is the cause of a build context that the build timeout ended.
var errBuildTimedOut = errors.New("build timed out")

// WithTimeout limits how long a build may run, counted from Build. Zero means no limit.
func (b *Builder) WithTimeout(d time.Duration) (*Builder, error) {
	if err := builder.ValidateTimeout("build timeout", d); err != nil {
		return nil, err
	}
	b.timeout = d
	return b, nil
}

// startTimer ends the build context with errBuildTimedOut once the build timeout passes.
func (b *Builder) startTimer(bs *buildState, cancel context.CancelCauseFunc) {
	if b.timeout == 0 {
		return
	}
	cause := fmt.Errorf("%w after %s", errBuildTimedOut, b.timeout)
	bs.timer = time.AfterFunc(b.timeout, func() { cancel(cause) })
}

// stopTimer releases the build timer once the build has returned.
func (bs *buildState) stopTimer() {
	if bs.timer != nil {
		bs.timer.Stop()
	}
}

// stopped reports whether the build context has ended. Cancel already
// recorded a cancelled build, so only a timeout is recorded here.
func (b *Builder) stopped(ctx context.Context, bs *buildState, logWriter *dbLogWriter) bool {
	if ctx.Err() == nil {
		return false
	}
	cause := context.Cause(ctx)
	if !errors.Is(cause, errBuildTimedOut) {
		return true
	}

	msg := cause.Error()
	b.mu.Lock()
	if bs.status.Phase != builder.BuildBuilding {
		// A Cancel that raced the timer has already recorded the build.
		b.mu.Unlock()
		return true
	}
	bs.status.Phase = builder.BuildError
	bs.status.Message = msg
	b.mu.Unlock()

	if logWriter != nil {
		fmt.Fprintf(logWriter, "\n%s\n", msg)
		logWriter.Flush()
	}
	if b.store != nil {
		_ = b.updateDBPhase(context.Background(), bs.status.ID, store.ArtifactError, msg)
	}
	return true
}
