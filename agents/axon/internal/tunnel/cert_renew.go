package tunnel

import (
	"context"
	"log"
	"time"

	"github.com/hashicorp/yamux"
)

const (
	// DefaultCertCheckInterval defines how often an active mTLS session checks certificate expiration.
	DefaultCertCheckInterval = 12 * time.Hour
	// DefaultCertRetryInterval defines how quickly the loop retries after a check or rotation error.
	DefaultCertRetryInterval = 15 * time.Minute
	// DefaultCertRenewWindow defines the remaining lifetime threshold that triggers automatic renewal.
	DefaultCertRenewWindow = 30 * 24 * time.Hour
)

type certCheckFn func(certFile string, renewWindow time.Duration) (bool, time.Time, error)
type certRotateFn func(session *yamux.Session, target CoreTarget) (time.Time, error)

func (a *Agent) certRotationLoopForTarget(ctx context.Context, session *yamux.Session, target CoreTarget) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[axon][%s] recovered panic in cert rotation loop: %v", target.Name, r)
		}
	}()
	runCertRotationLoopWithRetry(
		ctx,
		session,
		target,
		DefaultCertCheckInterval,
		DefaultCertRetryInterval,
		DefaultCertRenewWindow,
		NeedsCertRotation,
		RotateTargetCertificate,
	)
}

func runCertRotationLoop(
	ctx context.Context,
	session *yamux.Session,
	target CoreTarget,
	interval time.Duration,
	renewWindow time.Duration,
	checkFn certCheckFn,
	rotateFn certRotateFn,
) {
	runCertRotationLoopWithRetry(
		ctx,
		session,
		target,
		interval,
		DefaultCertRetryInterval,
		renewWindow,
		checkFn,
		rotateFn,
	)
}

func runCertRotationLoopWithRetry(
	ctx context.Context,
	session *yamux.Session,
	target CoreTarget,
	interval time.Duration,
	retryInterval time.Duration,
	renewWindow time.Duration,
	checkFn certCheckFn,
	rotateFn certRotateFn,
) {
	if ctx == nil || ctx.Err() != nil || session == nil || session.IsClosed() || checkFn == nil {
		return
	}
	if interval <= 0 {
		interval = DefaultCertCheckInterval
	}
	if retryInterval <= 0 {
		retryInterval = DefaultCertRetryInterval
	}
	if retryInterval > interval {
		retryInterval = interval
	}
	if renewWindow <= 0 {
		renewWindow = DefaultCertRenewWindow
	}

	checkAndRotate := func() bool {
		if ctx.Err() != nil || session.IsClosed() {
			return false
		}
		needs, _, err := checkFn(target.CertFile, renewWindow)
		if err != nil {
			log.Printf("[axon][%s] warning: certificate expiry check failed for %s: %v", target.Name, target.CertFile, err)
			return true
		}
		if !needs || rotateFn == nil {
			return false
		}
		newExp, rErr := rotateFn(session, target)
		if rErr != nil {
			log.Printf("[axon][%s] warning: mTLS client certificate rotation failed: %v", target.Name, rErr)
			return true
		}
		log.Printf("[axon][%s] rotated mTLS client certificate (new expiry=%s)", target.Name, newExp.Format(time.RFC3339))
		return false
	}

	// Perform an immediate check on connect before waiting for periodic ticks.
	currentInterval := interval
	if checkAndRotate() {
		currentInterval = retryInterval
	}
	if ctx.Err() != nil || session.IsClosed() {
		return
	}

	ticker := time.NewTicker(currentInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-session.CloseChan():
			return
		case <-ticker.C:
			nextInterval := interval
			if checkAndRotate() {
				nextInterval = retryInterval
			}
			if nextInterval != currentInterval {
				ticker.Reset(nextInterval)
				currentInterval = nextInterval
			}
		}
	}
}
