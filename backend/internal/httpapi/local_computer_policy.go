package httpapi

import (
	"context"
	"errors"
	"fmt"

	"tugantry/backend/internal/workspace"
)

var errLocalComputerSharedTask = errors.New("local computer is unavailable for shared tasks")
var errLocalComputerPolicyUnavailable = errors.New("local computer task policy unavailable")

var sharedTaskLocalComputerSkills = []string{"local-computer"}

// personalLocalComputerTask resolves the task through the employee Runtime and
// then fails closed when the task has any active member or group binding. Local
// computer access is deliberately a personal-task capability: even the owner
// cannot lend their Connector to a shared task.
func (s *Server) personalLocalComputerTask(ctx context.Context, ownerResource, taskID string) (workspace.Task, error) {
	task, err := s.resolveTask(ctx, ownerResource, taskID)
	if err != nil {
		return workspace.Task{}, err
	}
	owner, err := s.workspace.DirectoryUserByResourceKey(ctx, ownerResource)
	if err != nil {
		return workspace.Task{}, fmt.Errorf("%w: %v", errLocalComputerPolicyUnavailable, err)
	}
	shared, err := s.workspace.TaskLocalComputerRestricted(ctx, owner.Subject, task.ID)
	if err != nil {
		return workspace.Task{}, fmt.Errorf("%w: %v", errLocalComputerPolicyUnavailable, err)
	}
	if shared {
		return workspace.Task{}, errLocalComputerSharedTask
	}
	return task, nil
}

func disableLocalComputerSkills(disabled []string) []string {
	result := append([]string(nil), disabled...)
	for _, required := range sharedTaskLocalComputerSkills {
		found := false
		for _, current := range result {
			if current == required {
				found = true
				break
			}
		}
		if !found {
			result = append(result, required)
		}
	}
	return result
}

func (s *Server) disableLocalComputerForSharedTask(ctx context.Context, ownerSubject, taskID string, disabled []string) ([]string, error) {
	shared, err := s.workspace.TaskLocalComputerRestricted(ctx, ownerSubject, taskID)
	if err != nil {
		return nil, err
	}
	if !shared {
		return disabled, nil
	}
	return disableLocalComputerSkills(disabled), nil
}
