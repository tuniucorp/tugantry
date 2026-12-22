package wecom

import (
	"testing"

	"tugantry/backend/internal/integration"
)

func TestWeComWritesRequireTrustedConfirmation(t *testing.T) {
	operations := Operations()
	if len(operations) != 2 {
		t.Fatalf("operation count=%d", len(operations))
	}
	found := map[string]bool{}
	for _, operation := range operations {
		found[operation.Name] = true
		if operation.Provider != Provider || operation.Risk != integration.RiskWrite || operation.Transport != integration.TransportWorkerRPC || !operation.RequiresCredential || !operation.RequiresConfirmation || operation.Confirmation == nil {
			t.Fatalf("operation is not confirmation-bound: %+v", operation)
		}
	}
	if !found[OperationMessageSend] || !found[OperationFileSendSelf] {
		t.Fatalf("missing reviewed operations: %+v", found)
	}
}
