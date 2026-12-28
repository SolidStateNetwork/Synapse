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
	runCertRotationLoop(
		ctx,
		session,
		target,
		DefaultCertCheckInterval,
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
	if ctx == nil || ctx.Err() != nil || session == nil || session.IsClosed() || checkFn == nil {
		return
	}
	if interval <= 0 {
		interval = DefaultCertCheckInterval
	}
	if renewWindow <= 0 {
		renewWindow = DefaultCertRenewWindow
	}

	checkAndRotate := func() {
		if ctx.Err() != nil || session.IsClosed() {
			return
		}
		needs, _, err := checkFn(target.CertFile, renewWindow)
		if err != nil {
			log.Printf("[axon][%s] warning: certificate expiry check failed for %s: %v", target.Name, target.CertFile, err)
			return
		}
		if !needs || rotateFn == nil {
			return
		}
		newExp, rErr := rotateFn(session, target)
		if rErr != nil {
			log.Printf("[axon][%s] warning: mTLS client certificate rotation failed: %v", target.Name, rErr)
			return
		}
		log.Printf("[axon][%s] rotated mTLS client certificate (new expiry=%s)", target.Name, newExp.Format(time.RFC3339))
	}

	// Perform an immediate check on connect before waiting for periodic ticks.
	checkAndRotate()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-session.CloseChan():
			return
		case <-ticker.C:
			checkAndRotate()
		}
	}
}
