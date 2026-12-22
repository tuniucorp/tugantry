package integration

import "testing"

func TestRegistryRejectsUnconfirmedWriteOperation(t *testing.T) {
	if _, err := NewRegistry(Operation{Provider: "gitea", Name: "pulls.edit", Risk: RiskWrite, Transport: TransportHTTP}); err == nil {
		t.Fatal("unconfirmed write operation was accepted")
	}
}

func TestRegistryRejectsUntrustedConfirmationPresentation(t *testing.T) {
	if _, err := NewRegistry(Operation{Provider: "gitea", Name: "pulls.edit", Risk: RiskWrite, Transport: TransportHTTP, RequiresConfirmation: true}); err == nil {
		t.Fatal("confirmed operation without trusted presentation was accepted")
	}
}

func TestRegistryOnlyResolvesStaticOperations(t *testing.T) {
	r, err := NewRegistry(Operation{Provider: "gitea", Name: "pulls.inspect", Risk: RiskRead, Transport: TransportHTTP, RequiresCredential: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Resolve("gitea", "pulls.inspect"); !ok {
		t.Fatal("registered operation missing")
	}
	if _, ok := r.Resolve("gitea", "admin.delete"); ok {
		t.Fatal("unreviewed operation was dynamically enabled")
	}
}
