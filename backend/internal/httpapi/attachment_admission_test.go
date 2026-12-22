package httpapi

import "testing"

func TestAttachmentAdmissionPerUserAndReplicaBounds(t *testing.T) {
	admission := newAttachmentAdmission(5, 2, 2)

	// One user can occupy at most 2 slots and cannot starve other users.
	r1, ok := admission.acquire("user-a", false)
	if !ok {
		t.Fatal("user-a slot 1 rejected")
	}
	r2, ok := admission.acquire("user-a", false)
	if !ok {
		t.Fatal("user-a slot 2 rejected")
	}
	if _, ok := admission.acquire("user-a", false); ok {
		t.Fatal("user-a exceeded per-user limit")
	}

	// Other employees on the same replica can still upload concurrently.
	r3, ok := admission.acquire("user-b", false)
	if !ok {
		t.Fatal("user-b slot 1 rejected")
	}
	r4, ok := admission.acquire("user-b", true)
	if !ok {
		t.Fatal("user-b automation slot rejected")
	}
	r5, ok := admission.acquire("user-c", true)
	if !ok {
		t.Fatal("user-c automation slot rejected")
	}

	// Replica total cap (5) rejects the 6th concurrent upload.
	if _, ok := admission.acquire("user-d", false); ok {
		t.Fatal("replica total cap bypassed")
	}

	// Free one regular slot; a 3rd automation upload must still be blocked by
	// maxAutomation=2, while a regular upload from user-d succeeds.
	r1()
	r1() // idempotent release must not underflow
	if _, ok := admission.acquire("user-d", true); ok {
		t.Fatal("automation sub-cap bypassed")
	}
	r6, ok := admission.acquire("user-d", false)
	if !ok {
		t.Fatal("user-d regular slot rejected after release")
	}

	// Release all slots and confirm clean state.
	for _, release := range []func(){r2, r3, r4, r5, r6} {
		release()
	}
	if admission.total != 0 || admission.automation != 0 || len(admission.byUser) != 0 {
		t.Fatalf("leaked admission state: total=%d automation=%d users=%v", admission.total, admission.automation, admission.byUser)
	}
}
