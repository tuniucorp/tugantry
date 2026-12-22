package integration

import (
	"errors"
	"sort"
	"strings"
	"sync"
)

type Risk string

const (
	RiskRead  Risk = "read"
	RiskWrite Risk = "write"
)

type Transport string

const (
	TransportHTTP      Transport = "http"
	TransportWorkerRPC Transport = "worker_rpc"
	TransportMCP       Transport = "mcp"
)

// ConfirmationPresentation is trusted UI metadata for a statically reviewed
// write operation. Runtime and model output cannot override these fields.
type ConfirmationPresentation struct {
	Title           string
	RiskDescription string
	ConfirmLabel    string
	RejectLabel     string
}

// Operation is a statically reviewed Backend capability. Runtime Skills may
// select an operation, but cannot discover and enable unreviewed remote APIs.
type Operation struct {
	Provider             string
	Name                 string
	Risk                 Risk
	Transport            Transport
	RequiresCredential   bool
	RequiresConfirmation bool
	ProviderAuthorizes   bool
	Confirmation         *ConfirmationPresentation
}

type Registry struct {
	mu         sync.RWMutex
	operations map[string]Operation
}

func NewRegistry(operations ...Operation) (*Registry, error) {
	r := &Registry{operations: make(map[string]Operation, len(operations))}
	for _, operation := range operations {
		if err := r.Register(operation); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *Registry) Register(operation Operation) error {
	operation.Provider = strings.TrimSpace(operation.Provider)
	operation.Name = strings.TrimSpace(operation.Name)
	if operation.Provider == "" || operation.Name == "" {
		return errors.New("integration operation requires provider and name")
	}
	if operation.Risk != RiskRead && operation.Risk != RiskWrite {
		return errors.New("integration operation has invalid risk")
	}
	if operation.Risk == RiskWrite && !operation.RequiresConfirmation && !operation.ProviderAuthorizes {
		return errors.New("write integration operation requires confirmation or provider-enforced authorization")
	}
	if operation.RequiresConfirmation && (operation.Confirmation == nil || strings.TrimSpace(operation.Confirmation.Title) == "" || strings.TrimSpace(operation.Confirmation.RiskDescription) == "" || strings.TrimSpace(operation.Confirmation.ConfirmLabel) == "" || strings.TrimSpace(operation.Confirmation.RejectLabel) == "") {
		return errors.New("confirmed integration operation requires trusted presentation")
	}
	key := operation.Provider + "/" + operation.Name
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.operations[key]; exists {
		return errors.New("duplicate integration operation")
	}
	r.operations[key] = operation
	return nil
}

func (r *Registry) Resolve(provider, name string) (Operation, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	operation, ok := r.operations[strings.TrimSpace(provider)+"/"+strings.TrimSpace(name)]
	return operation, ok
}

func (r *Registry) Operations(provider string) []Operation {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var result []Operation
	for _, operation := range r.operations {
		if operation.Provider == provider {
			result = append(result, operation)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}
