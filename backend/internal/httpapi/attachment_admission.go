package httpapi

import "sync"

// attachmentAdmission enforces bounded replica-wide and per-user upload
// concurrency without letting a single employee starve other users on the same
// Backend replica. Automation uploads carry an independent sub-cap because the
// idempotency middleware spools the raw request body before multipart parsing.
//
// Disk worst-case on emptyDir (512 MiB):
//
//	3 regular uploads * 51 MiB + 2 automation uploads * (51 + 51) MiB = 357 MiB.
type attachmentAdmission struct {
	mu            sync.Mutex
	maxTotal      int
	maxPerUser    int
	maxAutomation int
	total         int
	automation    int
	byUser        map[string]int
}

func newAttachmentAdmission(maxTotal, maxPerUser, maxAutomation int) *attachmentAdmission {
	return &attachmentAdmission{
		maxTotal:      maxTotal,
		maxPerUser:    maxPerUser,
		maxAutomation: maxAutomation,
		byUser:        map[string]int{},
	}
}

func (a *attachmentAdmission) acquire(userKey string, automation bool) (func(), bool) {
	if userKey == "" {
		userKey = "_anonymous"
	}
	a.mu.Lock()
	if a.total >= a.maxTotal || a.byUser[userKey] >= a.maxPerUser || (automation && a.automation >= a.maxAutomation) {
		a.mu.Unlock()
		return nil, false
	}
	a.total++
	a.byUser[userKey]++
	if automation {
		a.automation++
	}
	a.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			a.mu.Lock()
			a.total--
			if a.byUser[userKey] <= 1 {
				delete(a.byUser, userKey)
			} else {
				a.byUser[userKey]--
			}
			if automation {
				a.automation--
			}
			a.mu.Unlock()
		})
	}, true
}
