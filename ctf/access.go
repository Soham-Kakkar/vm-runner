// Decides whether a CTF is open right now and who may see it.

package ctf

import (
	"strings"
	"time"
)

// IsOpen reports whether a CTF is publicly available at the given time.
func IsOpen(ctf CTF, now time.Time) bool {
	return ctf.Visibility == CTFVisibilityPublic && ctf.Status == CTFStatusPublished &&
		(ctf.StartTime == nil || !now.Before(*ctf.StartTime)) &&
		(ctf.EndTime == nil || now.Before(*ctf.EndTime))
}

// CanAccess includes preview access for creators and administrators. The caller
// supplies an authenticated identity from its own authentication system.
func CanAccess(userID string, admin bool, ctf CTF, now time.Time) bool {
	if userID == "" {
		return false
	}

	creator := strings.TrimSpace(ctf.Maker)

	if creator == "" {
		creator = strings.TrimSpace(ctf.OwnerID)
	}

	return admin || (creator != "" && creator != "unknown" && creator != "system" && userID == creator) || IsOpen(ctf, now)
}
