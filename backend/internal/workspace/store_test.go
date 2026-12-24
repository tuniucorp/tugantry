package workspace

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

func TestStorePersistsWorkspaceAndEnforcesOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tugantry.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	projects, err := store.List(context.Background(), "employee-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || len(projects[0].Tasks) != 1 {
		t.Fatalf("projects=%+v", projects)
	}
	if projects[0].Name != "项目 1" {
		t.Fatalf("default project name=%q", projects[0].Name)
	}
	if !regexp.MustCompile(`^[a-f0-9]{4}$`).MatchString(projects[0].Key) {
		t.Fatalf("project key=%q", projects[0].Key)
	}
	task, err := store.CreateTask(context.Background(), "employee-a", projects[0].ID, "并发任务")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResolveTask(context.Background(), "employee-a", task.ID); err != nil {
		t.Fatal("owner must access task")
	}
	if !regexp.MustCompile(`^[a-f0-9]{4}$`).MatchString(task.Key) {
		t.Fatalf("task key=%q", task.Key)
	}
	if task.ProjectKey != projects[0].Key {
		t.Fatalf("task project key=%q", task.ProjectKey)
	}
	codexTask, err := store.CreateTaskWithEngine(context.Background(), "employee-a", projects[0].ID, "代码任务", "codex")
	if err != nil || codexTask.Engine != "codex" {
		t.Fatalf("codex task=%+v err=%v", codexTask, err)
	}
	if _, err := store.ResolveTask(context.Background(), "employee-b", task.ID); err == nil {
		t.Fatal("another owner accessed task")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	projects, err = reopened.List(context.Background(), "employee-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(projects[0].Tasks) != 3 {
		t.Fatalf("persisted tasks=%d", len(projects[0].Tasks))
	}
	foundCodex := false
	for _, persisted := range projects[0].Tasks {
		foundCodex = foundCodex || persisted.ID == codexTask.ID && persisted.Engine == "codex"
	}
	if !foundCodex {
		t.Fatal("Codex engine was not persisted")
	}
	if projects[0].Tasks[0].Key == projects[0].Tasks[1].Key {
		t.Fatal("task keys must be unique within an employee workspace")
	}
	created, err := reopened.CreateProject(context.Background(), "employee-a", "项目 2")
	if err != nil {
		t.Fatal(err)
	}
	if created.Name != "项目 2" || len(created.Tasks) != 1 || created.Tasks[0].Name != "任务 1" {
		t.Fatalf("created project=%+v", created)
	}
	if created.Key == projects[0].Key {
		t.Fatal("project keys must be unique within an employee workspace")
	}
}

func TestPersonalOpenAITaskRequiresCodexAndCanBeShared(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	owner := DirectoryUser{Subject: "alice-subject", ResourceKey: "alice-resource", Username: "alice", DisplayName: "Alice"}
	member := DirectoryUser{Subject: "bob-subject", ResourceKey: "bob-resource", Username: "bob", DisplayName: "Bob"}
	for _, user := range []DirectoryUser{owner, member} {
		if err = store.UpsertDirectoryUser(ctx, user); err != nil {
			t.Fatal(err)
		}
	}
	projects, err := store.List(ctx, owner.ResourceKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.SetTaskModel(ctx, owner.ResourceKey, projects[0].Tasks[0].ID, OpenAICodexModelID); err == nil {
		t.Fatal("Pi task accepted the personal OpenAI model")
	}
	codexTask, err := store.CreateTaskWithEngine(ctx, owner.ResourceKey, projects[0].ID, "个人 Codex", "codex")
	if err != nil {
		t.Fatal(err)
	}
	codexTask, err = store.SetTaskModel(ctx, owner.ResourceKey, codexTask.ID, OpenAICodexModelID)
	if err != nil || codexTask.ModelID != OpenAICodexModelID || codexTask.ReasoningEffort != "medium" {
		t.Fatalf("task=%+v err=%v", codexTask, err)
	}
	if _, err = store.ShareTask(ctx, owner, projects[0], codexTask, member); err != nil {
		t.Fatalf("share personal OpenAI task: %v", err)
	}
	if members, memberErr := store.TaskMembers(ctx, owner.Subject, codexTask.ID); memberErr != nil || len(members) != 1 || members[0].Username != member.Username {
		t.Fatalf("members=%+v err=%v", members, memberErr)
	}
	shared, err := store.ResolveSharedTask(ctx, member.Subject, codexTask.ID)
	if err != nil || shared.ModelID != OpenAICodexModelID || shared.ReasoningEffort != "medium" {
		t.Fatalf("shared=%+v err=%v", shared, err)
	}
}

func TestDingTalkTaskBindingRequiresRegistrationAndSurvivesLastMemberRemoval(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	owner := DirectoryUser{Subject: "alice", ResourceKey: "rk-alice", Username: "alice", DisplayName: "Alice"}
	member := DirectoryUser{Subject: "bob", ResourceKey: "rk-bob", Username: "bob", DisplayName: "Bob"}
	for _, user := range []DirectoryUser{owner, member} {
		if err = store.UpsertDirectoryUser(ctx, user); err != nil {
			t.Fatal(err)
		}
	}
	projects, err := store.List(ctx, owner.ResourceKey)
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	if restricted, restrictionErr := store.TaskLocalComputerRestricted(ctx, owner.Subject, task.ID); restrictionErr != nil || restricted {
		t.Fatalf("personal task restricted=%v err=%v", restricted, restrictionErr)
	}
	if _, err = store.BindDingTalkTask(ctx, owner.Subject, task.ID, "cid-1", "TuGantry测试"); err == nil {
		t.Fatal("unshared task must not be bindable")
	}
	membership, err := store.ShareTask(ctx, owner, projects[0], task, member)
	if err != nil {
		t.Fatal(err)
	}
	if restricted, restrictionErr := store.TaskLocalComputerRestricted(ctx, owner.Subject, task.ID); restrictionErr != nil || !restricted {
		t.Fatalf("shared task restricted=%v err=%v", restricted, restrictionErr)
	}
	if _, err = store.BindDingTalkTask(ctx, owner.Subject, task.ID, "cid-1", "TuGantry测试"); err != nil {
		t.Fatal(err)
	}

	for _, user := range []DirectoryUser{owner, member, {Subject: "stranger", ResourceKey: "rk-stranger"}} {
		bindings, err := store.ListDingTalkBoundTaskIDs(ctx, user.Subject, user.ResourceKey)
		if err != nil || bindings[task.ID] != (user.Subject != "stranger") {
			t.Fatalf("binding visibility for %s: %v, %v", user.Subject, bindings, err)
		}
	}
	resolved, err := store.ResolveDingTalkTask(ctx, "cid-1", member.Subject)
	if err != nil || resolved.ID != task.ID {
		t.Fatalf("resolved=%+v err=%v", resolved, err)
	}
	if _, err = store.RemoveTaskMember(ctx, owner.Subject, task.ID, membership.ID); err != nil {
		t.Fatal(err)
	}
	if bindings, err := store.ListDingTalkBoundTaskIDs(ctx, member.Subject, member.ResourceKey); err != nil || bindings[task.ID] {
		t.Fatalf("revoked member sees binding: %v", err)
	}
	if _, err = store.DingTalkTaskBinding(ctx, owner.Subject, task.ID); err != nil {
		t.Fatalf("binding should keep task shared after final member removal: %v", err)
	}
	if shared, sharedErr := store.TaskShared(ctx, owner.Subject, task.ID); sharedErr != nil || !shared {
		t.Fatalf("bound task shared=%v err=%v", shared, sharedErr)
	}
}

func TestDingTalkFirstAtGrantAndUnbindRevokesOnlyAutomaticMembers(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	owner := DirectoryUser{Subject: "alice", ResourceKey: "rk-alice", Username: "alice", DisplayName: "Alice"}
	member := DirectoryUser{Subject: "bob", ResourceKey: "rk-bob", Username: "bob", DisplayName: "Bob"}
	automatic := DirectoryUser{Subject: "charlie", ResourceKey: "rk-charlie", Username: "charlie", DisplayName: "Charlie"}
	for _, user := range []DirectoryUser{owner, member, automatic} {
		if err = store.UpsertDirectoryUser(ctx, user); err != nil {
			t.Fatal(err)
		}
	}
	projects, err := store.List(ctx, owner.ResourceKey)
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	membership, err := store.ShareTask(ctx, owner, projects[0], task, member)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.RemoveTaskMember(ctx, owner.Subject, task.ID, membership.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.BindDingTalkTaskFromRuntime(ctx, owner.ResourceKey, task.ID, "cid-partial", "部分共享群"); err != nil {
		t.Fatal(err)
	}
	updates, err := store.ListSharedTaskUpdates(ctx, owner.Subject)
	if err != nil || len(updates) != 1 || updates[0].TaskID != task.ID {
		t.Fatalf("bound task was not marked shared for owner: updates=%+v err=%v", updates, err)
	}
	if added, grantErr := store.GrantDingTalkTaskMember(ctx, "cid-partial", member.Subject); grantErr != nil || !added {
		t.Fatalf("first @ grant: added=%v err=%v", added, grantErr)
	}
	members, err := store.TaskMembers(ctx, owner.Subject, task.ID)
	if err != nil || len(members) != 1 || members[0].Username != "bob" {
		t.Fatalf("mapped member was not shared: members=%+v err=%v", members, err)
	}
	if _, err = store.ShareTask(ctx, owner, projects[0], task, member); err != nil {
		t.Fatal(err)
	}
	if added, grantErr := store.GrantDingTalkTaskMember(ctx, "cid-partial", automatic.Subject); grantErr != nil || !added {
		t.Fatalf("second @ grant: added=%v err=%v", added, grantErr)
	}
	_, revokedSubjects, err := store.UnbindDingTalkTaskFromRuntime(ctx, owner.ResourceKey, task.ID)
	if err != nil || len(revokedSubjects) != 1 || revokedSubjects[0] != automatic.Subject {
		t.Fatalf("automatic revocation: subjects=%+v err=%v", revokedSubjects, err)
	}
	if updates, err = store.ListSharedTaskUpdates(ctx, owner.Subject); err != nil || len(updates) != 1 || updates[0].TaskID != task.ID {
		t.Fatalf("manual member should keep task shared after unbind: updates=%+v err=%v", updates, err)
	}
	members, err = store.TaskMembers(ctx, owner.Subject, task.ID)
	if err != nil || len(members) != 1 || members[0].Username != "bob" {
		t.Fatalf("manual member was not preserved: members=%+v err=%v", members, err)
	}
	if _, err = store.DingTalkTaskBinding(ctx, owner.Subject, task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("binding survived unbind: %v", err)
	}
}

func TestStoreSharesTaskByDirectoryIdentityAndRevokesAccess(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	alice := DirectoryUser{Subject: "subject-alice", ResourceKey: "resource-alice", Username: "alice", DisplayName: "Alice"}
	bob := DirectoryUser{Subject: "subject-bob", ResourceKey: "resource-bob", Username: "bob", DisplayName: "Bob"}
	for _, user := range []DirectoryUser{alice, bob} {
		if err = store.UpsertDirectoryUser(ctx, user); err != nil {
			t.Fatal(err)
		}
	}
	if resolved, resolveErr := store.DirectoryUserBySubject(ctx, bob.Subject); resolveErr != nil || resolved.ResourceKey != bob.ResourceKey {
		t.Fatalf("directory subject lookup=%+v err=%v", resolved, resolveErr)
	}
	projects, err := store.List(ctx, alice.Subject)
	if err != nil {
		t.Fatal(err)
	}
	project, task := projects[0], projects[0].Tasks[0]
	member, err := store.ShareTask(ctx, alice, project, task, bob)
	if err != nil {
		t.Fatal(err)
	}
	if member.Username != "bob" || member.ID == "" {
		t.Fatalf("member=%+v", member)
	}
	duplicate, err := store.ShareTask(ctx, alice, project, task, bob)
	if err != nil || duplicate.ID != member.ID {
		t.Fatalf("duplicate=%+v err=%v", duplicate, err)
	}
	shared, err := store.ListSharedTasks(ctx, bob.Subject)
	if err != nil || len(shared) != 1 {
		t.Fatalf("shared=%+v err=%v", shared, err)
	}
	if shared[0].ID != task.ID || shared[0].OwnerResourceKey != alice.ResourceKey || shared[0].OwnerUsername != "alice" {
		t.Fatalf("shared task=%+v", shared[0])
	}
	for _, subject := range []string{alice.Subject, bob.Subject} {
		updates, updateErr := store.ListSharedTaskUpdates(ctx, subject)
		if updateErr != nil || len(updates) != 1 || updates[0].TaskID != task.ID || updates[0].Version != 0 ||
			updates[0].Engine != task.Engine || updates[0].ModelID != task.ModelID {
			t.Fatalf("subject=%q updates=%+v err=%v", subject, updates, updateErr)
		}
	}
	if err = store.TouchSharedTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	updates, err := store.ListSharedTaskUpdates(ctx, alice.Subject)
	if err != nil || len(updates) != 1 || updates[0].Version != 1 {
		t.Fatalf("updated activity=%+v err=%v", updates, err)
	}
	if _, err = store.ResolveSharedTask(ctx, "subject-other", task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unexpected non-member access err=%v", err)
	}
	if _, err = store.RemoveTaskMember(ctx, bob.Subject, task.ID, member.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("non-owner removed member: %v", err)
	}
	memberSubject, err := store.RemoveTaskMember(ctx, alice.Subject, task.ID, member.ID)
	if err != nil || memberSubject != bob.Subject {
		t.Fatalf("memberSubject=%q err=%v", memberSubject, err)
	}
	if shared, err = store.ListSharedTasks(ctx, bob.Subject); err != nil || len(shared) != 0 {
		t.Fatalf("revoked shared=%+v err=%v", shared, err)
	}
	if updates, err = store.ListSharedTaskUpdates(ctx, bob.Subject); err != nil || len(updates) != 0 {
		t.Fatalf("revoked updates=%+v err=%v", updates, err)
	}
}

func TestStoreCreatesOneVerifiedMigrationBackup(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	projects, err := store.List(context.Background(), "employee")
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "navigation-backup.db")
	if err = store.BackupIfMissing(context.Background(), backup); err != nil {
		t.Fatal(err)
	}
	if _, err = store.CreateTask(context.Background(), "employee", projects[0].ID, "备份后任务"); err != nil {
		t.Fatal(err)
	}
	if err = store.BackupIfMissing(context.Background(), backup); err != nil {
		t.Fatal(err)
	}
	copy, err := sql.Open("sqlite", "file:"+backup+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	var tasks int
	if err = copy.QueryRow(`SELECT count(*) FROM tasks WHERE owner='employee'`).Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if tasks != 1 {
		t.Fatalf("backup was overwritten: tasks=%d", tasks)
	}
}

func TestStorePersistsEmployeeSkillPreferencesAndDefaultsToEnabled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tugantry.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	disabled, err := store.DisabledSkills(ctx, "employee-a")
	if err != nil || len(disabled) != 0 {
		t.Fatalf("default disabled=%v err=%v", disabled, err)
	}
	if err = store.SetSkillEnabled(ctx, "employee-a", "dws", false); err != nil {
		t.Fatal(err)
	}
	if err = store.SetSkillEnabled(ctx, "employee-a", "qichacha", false); err != nil {
		t.Fatal(err)
	}
	if err = store.SetSkillEnabled(ctx, "employee-a", "scm-git", false); err != nil {
		t.Fatal(err)
	}
	if err = store.SetSkillEnabled(ctx, "employee-b", "markitdown", false); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	disabled, err = store.DisabledSkills(ctx, "employee-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(disabled) != 3 || disabled[0] != "dws" || disabled[1] != "qichacha" || disabled[2] != "scm-git" {
		t.Fatalf("employee-a disabled=%v", disabled)
	}
	if err = store.SetSkillEnabled(ctx, "employee-a", "dws", true); err != nil {
		t.Fatal(err)
	}
	disabled, err = store.DisabledSkills(ctx, "employee-a")
	if err != nil || len(disabled) != 2 || disabled[0] != "qichacha" || disabled[1] != "scm-git" {
		t.Fatalf("employee-a updated disabled=%v err=%v", disabled, err)
	}
	if err = store.SetSkillEnabled(ctx, "employee-a", "scm-git", true); err != nil {
		t.Fatal(err)
	}
	disabled, err = store.DisabledSkills(ctx, "employee-a")
	if err != nil || len(disabled) != 1 || disabled[0] != "qichacha" {
		t.Fatalf("updated skill preference=%v err=%v", disabled, err)
	}
	other, err := store.DisabledSkills(ctx, "employee-b")
	if err != nil || len(other) != 1 || other[0] != "markitdown" {
		t.Fatalf("employee-b disabled=%v err=%v", other, err)
	}
}

func TestStorePersistsEmployeeDefaultAgentAndUsesItForNewProjects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tugantry.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if engine, _, getErr := store.AgentSettings(ctx, "employee"); getErr != nil || engine != "pi" {
		t.Fatalf("default engine=%q err=%v", engine, getErr)
	}
	if err = store.SetAgentSettings(ctx, "employee", "codex", DefaultModelID); err != nil {
		t.Fatal(err)
	}
	projects, err := store.List(ctx, "employee")
	if err != nil || len(projects) != 1 || projects[0].Tasks[0].Engine != "codex" {
		t.Fatalf("projects=%+v err=%v", projects, err)
	}
	created, err := store.CreateProjectWithEngine(ctx, "employee", "代码项目", "codex")
	if err != nil || created.Tasks[0].Engine != "codex" {
		t.Fatalf("created=%+v err=%v", created, err)
	}
	if err = store.SetAgentSettings(ctx, "designer", "open-design", DefaultModelID); err == nil {
		t.Fatal("retired engine accepted")
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if engine, _, getErr := reopened.AgentSettings(ctx, "employee"); getErr != nil || engine != "codex" {
		t.Fatalf("persisted engine=%q err=%v", engine, getErr)
	}
	if err = reopened.SetAgentSettings(ctx, "employee", "other", DefaultModelID); err == nil {
		t.Fatal("invalid agent engine was accepted")
	}
}

func TestStoreArchivesAndRestoresTask(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	projects, err := store.List(context.Background(), "employee-a")
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	archived, err := store.ArchiveTask(context.Background(), "employee-a", task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if archived.ID != task.ID || archived.ProjectName != "项目 1" || archived.ArchivedAt == "" {
		t.Fatalf("archived=%+v", archived)
	}
	if _, err := store.ResolveTask(context.Background(), "employee-a", task.ID); err == nil {
		t.Fatal("archived task remained active")
	}
	listed, err := store.ListArchived(context.Background(), "employee-a")
	if err != nil || len(listed) != 1 || listed[0].ID != task.ID {
		t.Fatalf("listed=%+v err=%v", listed, err)
	}
	if other, _ := store.ListArchived(context.Background(), "employee-b"); len(other) != 0 {
		t.Fatal("archive leaked across owners")
	}
	restored, err := store.RestoreTask(context.Background(), "employee-a", task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResolveTask(context.Background(), "employee-a", task.ID); restored.ID != task.ID || err != nil {
		t.Fatalf("restored=%+v err=%v", restored, err)
	}
	listed, err = store.ListArchived(context.Background(), "employee-a")
	if err != nil || len(listed) != 0 {
		t.Fatalf("archive after restore=%+v err=%v", listed, err)
	}
}

func TestStoreArchivesProjectAndRestoresOnlyProjectArchivedTasks(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	projects, err := store.List(context.Background(), "employee-a")
	if err != nil {
		t.Fatal(err)
	}
	project := projects[0]
	separatelyArchived := project.Tasks[0]
	if _, err = store.ArchiveTask(context.Background(), "employee-a", separatelyArchived.ID); err != nil {
		t.Fatal(err)
	}
	activeTask, err := store.CreateTask(context.Background(), "employee-a", project.ID, "随项目归档")
	if err != nil {
		t.Fatal(err)
	}
	archived, err := store.ArchiveNavigationProject(context.Background(), "employee-a", project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(archived.Tasks) != 1 || archived.Tasks[0].ID != activeTask.ID {
		t.Fatalf("archived project=%+v", archived)
	}
	active, err := store.List(context.Background(), "employee-a")
	if err != nil || len(active) != 0 {
		t.Fatalf("active=%+v err=%v", active, err)
	}
	archivedProjects, err := store.ListArchivedProjects(context.Background(), "employee-a")
	if err != nil || len(archivedProjects) != 1 || archivedProjects[0].ID != project.ID {
		t.Fatalf("archived projects=%+v err=%v", archivedProjects, err)
	}
	if tasks, err := store.ListArchived(context.Background(), "employee-a"); err != nil || len(tasks) != 1 || tasks[0].ID != separatelyArchived.ID || !tasks[0].ProjectArchived {
		t.Fatalf("archived tasks while project hidden=%+v err=%v", tasks, err)
	}
	if _, err = store.RestoreNavigationTask(context.Background(), "employee-a", separatelyArchived.ID); !errors.Is(err, ErrProjectArchived) {
		t.Fatalf("restore task under archived project err=%v", err)
	}

	restored, err := store.RestoreNavigationProject(context.Background(), "employee-a", project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Tasks) != 1 || restored.Tasks[0].ID != activeTask.ID {
		t.Fatalf("restored=%+v", restored)
	}
	remaining, err := store.ListArchived(context.Background(), "employee-a")
	if err != nil || len(remaining) != 1 || remaining[0].ID != separatelyArchived.ID {
		t.Fatalf("remaining separately archived=%+v err=%v", remaining, err)
	}
	if remaining[0].ProjectArchived {
		t.Fatal("restored parent project must unlock its separately archived task")
	}
	if _, err = store.ResolveProject(context.Background(), "employee-b", project.ID); err == nil {
		t.Fatal("restored project leaked across owners")
	}
}

func TestStorePermanentlyDeletesArchivedRecordsWithinOwner(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	projects, err := store.List(context.Background(), "employee-a")
	if err != nil {
		t.Fatal(err)
	}
	project := projects[0]
	task := project.Tasks[0]
	if _, err = store.ArchiveTask(context.Background(), "employee-a", task.ID); err != nil {
		t.Fatal(err)
	}
	if err = store.DeleteArchivedTask(context.Background(), "employee-b", task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-owner task delete err=%v", err)
	}
	if err = store.DeleteArchivedTask(context.Background(), "employee-a", task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ResolveArchivedTask(context.Background(), "employee-a", task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted task resolve err=%v", err)
	}

	activeTask, err := store.CreateTask(context.Background(), "employee-a", project.ID, "随项目删除")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.ArchiveNavigationProject(context.Background(), "employee-a", project.ID); err != nil {
		t.Fatal(err)
	}
	if err = store.DeleteArchivedProject(context.Background(), "employee-b", project.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-owner project delete err=%v", err)
	}
	if err = store.DeleteArchivedProject(context.Background(), "employee-a", project.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ResolveArchivedProject(context.Background(), "employee-a", project.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted project resolve err=%v", err)
	}
	if _, err = store.ResolveArchivedTask(context.Background(), "employee-a", activeTask.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("project task was not cascade deleted: %v", err)
	}
}

func TestStoreExportsOnlyRequestedEmployeeNavigation(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	employeeA, err := store.List(context.Background(), "employee-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.List(context.Background(), "employee-b"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ArchiveTask(context.Background(), "employee-a", employeeA[0].Tasks[0].ID); err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.ExportNavigation(context.Background(), "employee-a")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Version != 3 || len(snapshot.Projects) != 1 || len(snapshot.ArchivedTasks) != 1 || snapshot.ArchivedTasks[0].ModelID != DefaultModelID {
		t.Fatalf("snapshot=%+v", snapshot)
	}
	if snapshot.Projects[0].Key == "" || snapshot.ArchivedTasks[0].ProjectKey != snapshot.Projects[0].Key {
		t.Fatalf("snapshot keys=%+v", snapshot)
	}
	if snapshot.Projects[0].Tasks == nil || len(snapshot.Projects[0].Tasks) != 0 {
		t.Fatalf("active tasks=%+v", snapshot.Projects[0].Tasks)
	}
}

func TestStoreRenamesOwnedProjectAndTask(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	projects, err := store.List(context.Background(), "employee-a")
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.RenameProject(context.Background(), "employee-a", projects[0].ID, "新项目名")
	if err != nil || project.Name != "新项目名" {
		t.Fatalf("project=%+v err=%v", project, err)
	}
	task, err := store.RenameTask(context.Background(), "employee-a", projects[0].Tasks[0].ID, "新任务名")
	if err != nil || task.Name != "新任务名" {
		t.Fatalf("task=%+v err=%v", task, err)
	}
	if _, err := store.RenameProject(context.Background(), "employee-b", project.ID, "越权"); err != sql.ErrNoRows {
		t.Fatalf("project owner err=%v", err)
	}
	if _, err := store.RenameTask(context.Background(), "employee-b", task.ID, "越权"); err != sql.ErrNoRows {
		t.Fatalf("task owner err=%v", err)
	}
}

func TestOpenMigratesLegacyTasksToShortKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	statements := []string{
		`CREATE TABLE projects (id TEXT PRIMARY KEY, owner TEXT NOT NULL, name TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE TABLE tasks (id TEXT PRIMARY KEY, project_id TEXT NOT NULL, owner TEXT NOT NULL, name TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`INSERT INTO projects VALUES ('project', 'employee', '我的工作台', 'now')`,
		`INSERT INTO tasks VALUES ('0123456789abcdef0123456789abcdef', 'project', 'employee', '旧任务', 'now')`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	task, err := store.ResolveTask(context.Background(), "employee", "0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[a-f0-9]{4}$`).MatchString(task.Key) {
		t.Fatalf("migrated key=%q", task.Key)
	}
	if !regexp.MustCompile(`^[a-f0-9]{4}$`).MatchString(task.ProjectKey) {
		t.Fatalf("migrated project key=%q", task.ProjectKey)
	}
	projects, err := store.List(context.Background(), "employee")
	if err != nil {
		t.Fatal(err)
	}
	if projects[0].Name != "项目 1" {
		t.Fatalf("migrated project name=%q", projects[0].Name)
	}
}

func TestOpenMigratesLegacyReasoningEffortToHigh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reasoning-effort.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	projects, err := store.List(context.Background(), "employee")
	if err != nil {
		t.Fatal(err)
	}
	taskID := projects[0].Tasks[0].ID
	if _, err = store.db.Exec(`UPDATE tasks SET reasoning_effort='xhigh' WHERE id=?`, taskID); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	task, err := store.ResolveTask(context.Background(), "employee", taskID)
	if err != nil || task.ReasoningEffort != DefaultReasoningEffort {
		t.Fatalf("task=%+v err=%v", task, err)
	}
}

func TestUpsertDirectoryUserSkipsUnchangedWrites(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	user := DirectoryUser{
		Subject:     "sub-1",
		ResourceKey: "res-1",
		Username:    "alice",
		DisplayName: "Alice",
		Email:       "alice@example.test",
	}
	if err = s.UpsertDirectoryUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	var firstUpdatedAt string
	if err = s.db.QueryRowContext(ctx, `SELECT updated_at FROM directory_users WHERE subject=?`, user.Subject).Scan(&firstUpdatedAt); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if err = s.UpsertDirectoryUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	var secondUpdatedAt string
	if err = s.db.QueryRowContext(ctx, `SELECT updated_at FROM directory_users WHERE subject=?`, user.Subject).Scan(&secondUpdatedAt); err != nil {
		t.Fatal(err)
	}
	if secondUpdatedAt != firstUpdatedAt {
		t.Fatalf("unchanged UpsertDirectoryUser rewrote row: before=%s after=%s", firstUpdatedAt, secondUpdatedAt)
	}
	user.DisplayName = "Alice Updated"
	time.Sleep(2 * time.Millisecond)
	if err = s.UpsertDirectoryUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	var thirdUpdatedAt, storedName string
	if err = s.db.QueryRowContext(ctx, `SELECT display_name, updated_at FROM directory_users WHERE subject=?`, user.Subject).Scan(&storedName, &thirdUpdatedAt); err != nil {
		t.Fatal(err)
	}
	if storedName != "Alice Updated" || thirdUpdatedAt == firstUpdatedAt {
		t.Fatalf("changed UpsertDirectoryUser did not update row: name=%q updated_at=%s", storedName, thirdUpdatedAt)
	}
}

func TestUpsertDirectoryUserMigratesLegacyBuiltinUsernameConflict(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "tugantry-migrate.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	builtinAdmin := DirectoryUser{
		Subject:     "builtin:admin",
		ResourceKey: "rk-builtin-1",
		Username:    "admin",
		DisplayName: "Admin",
	}
	if err = s.UpsertDirectoryUser(ctx, builtinAdmin); err != nil {
		t.Fatal(err)
	}
	oidcAdmin := DirectoryUser{
		Subject:     "oidc-kc-sub-1",
		ResourceKey: "rk-oidc-1",
		Username:    "admin",
		DisplayName: "TuGantry Admin",
		Email:       "admin@tugantry.local",
	}
	if err = s.UpsertDirectoryUser(ctx, oidcAdmin); err != nil {
		t.Fatalf("OIDC user upsert should reclaim builtin username cleanly: %v", err)
	}
	resolved, err := s.DirectoryUserByUsername(ctx, "admin")
	if err != nil || resolved.Subject != oidcAdmin.Subject {
		t.Fatalf("unexpected resolved user: %+v err=%v", resolved, err)
	}
	legacy, err := s.DirectoryUserBySubject(ctx, builtinAdmin.Subject)
	if err != nil || legacy.Username != "admin-rk-builtin-1" {
		t.Fatalf("unexpected legacy builtin row: %+v err=%v", legacy, err)
	}
	// Distinct non-builtin users still reject duplicate usernames.
	if err = s.UpsertDirectoryUser(ctx, DirectoryUser{
		Subject:     "oidc-kc-sub-2",
		ResourceKey: "rk-oidc-2",
		Username:    "admin",
		DisplayName: "Other",
	}); err == nil {
		t.Fatal("expected duplicate username across non-builtin subjects to fail")
	}
}

func TestDirectoryUserByEmailUniqueAndAmbiguous(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	alice := DirectoryUser{
		Subject:     "sub-alice",
		ResourceKey: "rk-alice",
		Username:    "alice",
		DisplayName: "Alice Wang",
		Email:       "Alice.Wang@Acme.Example",
	}
	if err = s.UpsertDirectoryUser(ctx, alice); err != nil {
		t.Fatal(err)
	}
	got, err := s.DirectoryUserByEmail(ctx, "alice.wang@acme.example")
	if err != nil || got.Subject != alice.Subject {
		t.Fatalf("expected unique case-insensitive match, got %+v err=%v", got, err)
	}
	if _, err = s.DirectoryUserByEmail(ctx, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected ErrNoRows for empty email, got %v", err)
	}
	// Duplicate email across two users must fail closed.
	if err = s.UpsertDirectoryUser(ctx, DirectoryUser{
		Subject:     "sub-alice-2",
		ResourceKey: "rk-alice-2",
		Username:    "alice2",
		DisplayName: "Alice Duplicate",
		Email:       "alice.wang@acme.example",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DirectoryUserByEmail(ctx, "alice.wang@acme.example"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected ambiguous email to fail closed with ErrNoRows, got %v", err)
	}
}
