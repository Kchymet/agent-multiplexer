package daemon

import (
	"log"
	"time"

	"amux/internal/envcompat"
)

const updateNoticeDelay = 30 * time.Minute

// Run only on the update worker, after releasing any admission locks.
// Confirmation polls, install failures and unrelated recovery never raise items.
func (d *Daemon) updateBlockerNotice(now time.Time) {
	if envcompat.Getenv("AMUX_UPDATE_BLOCKED_INBOX") != "1" || d.answers == nil {
		return
	}
	s := &d.selfUpdate
	version, reason := d.updatePending()
	if !s.blocked {
		s.blockedSince = time.Time{}
		if version != "" || s.lastNotice == "clear" {
			return
		}
		reason = ""
	} else {
		if s.blockedSince.IsZero() {
			s.blockedSince = now
		}
		if now.Sub(s.blockedSince) < updateNoticeDelay {
			return
		}
	}
	key := version + " " + reason
	if version == "" {
		key = "clear"
	}
	if key == s.lastNotice {
		return
	}
	if err := d.answers.SyncUpdateNotice(version, reason, now.UnixMilli()); err != nil {
		log.Printf("self-update: sync inbox notice: %v", err)
		return
	}
	s.lastNotice = key
}
