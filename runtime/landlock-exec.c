#define _GNU_SOURCE

#include <errno.h>
#include <fcntl.h>
#include <linux/audit.h>
#include <linux/filter.h>
#include <linux/landlock.h>
#include <linux/seccomp.h>
#include <signal.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/prctl.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <unistd.h>

#ifndef LANDLOCK_ACCESS_FS_REFER
#define LANDLOCK_ACCESS_FS_REFER (1ULL << 13)
#endif
#ifndef LANDLOCK_ACCESS_FS_TRUNCATE
#define LANDLOCK_ACCESS_FS_TRUNCATE (1ULL << 14)
#endif
#ifndef LANDLOCK_CREATE_RULESET_VERSION
#define LANDLOCK_CREATE_RULESET_VERSION (1U << 0)
#endif

#define EXIT_SANDBOX_FAILURE 125
static const char *error_prefix = "tugantry_landlock_error";
static void fail(const char *message);

/* The Office child needs no sockets, inherited identities or process inspection.
 * It uses the existing employee Runtime file permissions, without Landlock.
 * Keep this opt-in: collaborator commands retain their existing policy. */
static void restrict_office_process(void) {
#if defined(__x86_64__)
  const unsigned int arch = AUDIT_ARCH_X86_64;
#elif defined(__aarch64__)
  const unsigned int arch = AUDIT_ARCH_AARCH64;
#else
#error unsupported Office sandbox architecture
#endif
#define DENY_CALL(number) \
  BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, (number), 0, 1), \
  BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | EPERM)
  struct sock_filter filter[] = {
      BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, arch)),
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, arch, 1, 0),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS),
      BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr)),
#if defined(__x86_64__)
      BPF_JUMP(BPF_JMP | BPF_JGE | BPF_K, 0x40000000, 0, 1),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | EPERM),
#endif
      DENY_CALL(SYS_socket),
      DENY_CALL(SYS_socketpair),
      DENY_CALL(SYS_connect),
      DENY_CALL(SYS_ptrace),
      DENY_CALL(SYS_process_vm_readv),
      DENY_CALL(SYS_process_vm_writev),
#ifdef SYS_pidfd_getfd
      DENY_CALL(SYS_pidfd_getfd),
#endif
#ifdef SYS_io_uring_setup
      DENY_CALL(SYS_io_uring_setup),
      DENY_CALL(SYS_io_uring_enter),
      DENY_CALL(SYS_io_uring_register),
#endif
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW),
  };
#undef DENY_CALL
  struct sock_fprog program = {
      .len = (unsigned short)(sizeof(filter) / sizeof(filter[0])),
      .filter = filter,
  };
  if (prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &program) < 0)
    fail("office_seccomp");
}

static int landlock_create_ruleset_call(const struct landlock_ruleset_attr *attr,
                                        size_t size, __u32 flags) {
  return (int)syscall(SYS_landlock_create_ruleset, attr, size, flags);
}

static int landlock_add_rule_call(int ruleset_fd,
                                  enum landlock_rule_type rule_type,
                                  const void *rule_attr, __u32 flags) {
  return (int)syscall(SYS_landlock_add_rule, ruleset_fd, rule_type, rule_attr,
                      flags);
}

static int landlock_restrict_self_call(int ruleset_fd, __u32 flags) {
  return (int)syscall(SYS_landlock_restrict_self, ruleset_fd, flags);
}

static void fail(const char *message) {
  fprintf(stderr, "%s:%s:%s\n", error_prefix, message, strerror(errno));
  exit(EXIT_SANDBOX_FAILURE);
}

static __u64 read_access(void) {
  return LANDLOCK_ACCESS_FS_EXECUTE | LANDLOCK_ACCESS_FS_READ_FILE |
         LANDLOCK_ACCESS_FS_READ_DIR;
}

static __u64 write_access(int abi) {
  __u64 access =
      LANDLOCK_ACCESS_FS_WRITE_FILE | LANDLOCK_ACCESS_FS_REMOVE_DIR |
      LANDLOCK_ACCESS_FS_REMOVE_FILE | LANDLOCK_ACCESS_FS_MAKE_CHAR |
      LANDLOCK_ACCESS_FS_MAKE_DIR | LANDLOCK_ACCESS_FS_MAKE_REG |
      LANDLOCK_ACCESS_FS_MAKE_SOCK | LANDLOCK_ACCESS_FS_MAKE_FIFO |
      LANDLOCK_ACCESS_FS_MAKE_BLOCK | LANDLOCK_ACCESS_FS_MAKE_SYM;
  if (abi >= 2)
    access |= LANDLOCK_ACCESS_FS_REFER;
  if (abi >= 3)
    access |= LANDLOCK_ACCESS_FS_TRUNCATE;
  return access;
}

static void add_path_rule(int ruleset_fd, const char *path, __u64 access,
                          int required) {
  int path_fd = open(path, O_PATH | O_CLOEXEC);
  if (path_fd < 0) {
    if (!required && errno == ENOENT)
      return;
    fail("open_rule_path");
  }
  struct stat path_stat;
  if (fstat(path_fd, &path_stat) < 0) {
    close(path_fd);
    fail("stat_rule_path");
  }
  if (!S_ISDIR(path_stat.st_mode)) {
    __u64 file_access = LANDLOCK_ACCESS_FS_READ_FILE |
                        LANDLOCK_ACCESS_FS_WRITE_FILE |
                        LANDLOCK_ACCESS_FS_EXECUTE;
    if (access & LANDLOCK_ACCESS_FS_TRUNCATE)
      file_access |= LANDLOCK_ACCESS_FS_TRUNCATE;
    access &= file_access;
  }
  struct landlock_path_beneath_attr rule = {
      .allowed_access = access,
      .parent_fd = path_fd,
  };
  if (landlock_add_rule_call(ruleset_fd, LANDLOCK_RULE_PATH_BENEATH, &rule, 0) <
      0) {
    close(path_fd);
    fail("add_path_rule");
  }
  close(path_fd);
}

static int landlock_abi(void) {
  int abi =
      landlock_create_ruleset_call(NULL, 0, LANDLOCK_CREATE_RULESET_VERSION);
  if (abi < 1)
    fail("unsupported");
  return abi;
}

static int check_landlock(void) {
  int abi = landlock_abi();
  struct landlock_ruleset_attr ruleset_attr = {
      .handled_access_fs = read_access(),
  };
  int ruleset_fd =
      landlock_create_ruleset_call(&ruleset_attr, sizeof(ruleset_attr), 0);
  if (ruleset_fd < 0)
    fail("check_create_ruleset");
  add_path_rule(ruleset_fd, "/", read_access(), 1);
  if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) < 0)
    fail("check_no_new_privs");
  if (landlock_restrict_self_call(ruleset_fd, 0) < 0)
    fail("check_restrict_self");
  close(ruleset_fd);
  return abi;
}

static void usage(void) {
  fputs("usage: tugantry-landlock-exec --check | "
        "[--office-render] --cwd PATH [--rw PATH] -- PROGRAM [ARG...]\n",
        stderr);
  exit(EXIT_SANDBOX_FAILURE);
}

int main(int argc, char **argv) {
  if (argc == 2 && strcmp(argv[1], "--version") == 0) {
    puts("tugantry-landlock-exec 1");
    return 0;
  }
  if (argc == 2 && strcmp(argv[1], "--check") == 0) {
    int abi = check_landlock();
    printf("landlock-abi=%d\n", abi);
    return 0;
  }

  const char *cwd = NULL;
  const char *extra_rw[8];
  size_t extra_rw_count = 0;
  int office = 0;
  pid_t parent = getppid();
  int command_index = -1;
  for (int i = 1; i < argc; i++) {
    if (strcmp(argv[i], "--") == 0) {
      command_index = i + 1;
      break;
    }
    if (strcmp(argv[i], "--office-render") == 0) {
      office = 1;
      continue;
    }
    if (strcmp(argv[i], "--cwd") == 0 && i + 1 < argc) {
      cwd = argv[++i];
      continue;
    }
    if (strcmp(argv[i], "--rw") == 0 && i + 1 < argc &&
        extra_rw_count < sizeof(extra_rw) / sizeof(extra_rw[0])) {
      extra_rw[extra_rw_count++] = argv[++i];
      continue;
    }
    usage();
  }
  if (cwd == NULL || command_index < 0 || command_index >= argc ||
      (office && extra_rw_count != 0))
    usage();
  if (office)
    error_prefix = "tugantry_office_process_error";
  if (office && (prctl(PR_SET_PDEATHSIG, SIGKILL) < 0 ||
                 parent == 1 || getppid() != parent))
    fail("office_parent");
  if (chdir(cwd) < 0)
    fail("chdir");

  if (office) {
    if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) < 0)
      fail("office_no_new_privs");
    restrict_office_process();
    execvp(argv[command_index], &argv[command_index]);
    fail("exec");
  }

  /* Existing collaborator mode still requires and applies Landlock. */
  int abi = landlock_abi();
  __u64 read = read_access();
  __u64 handled = read | write_access(abi);
  struct landlock_ruleset_attr ruleset_attr = {
      .handled_access_fs = handled,
  };
  int ruleset_fd =
      landlock_create_ruleset_call(&ruleset_attr, sizeof(ruleset_attr), 0);
  if (ruleset_fd < 0)
    fail("create_ruleset");

  const char *readonly_paths[] = {
      "/bin",
      "/usr",
      "/lib",
      "/lib64",
      "/etc",
      "/dev/null",
      "/dev/urandom",
      "/dev/random",
      "/opt/tugantry/python-tools",
  };
  for (size_t i = 0;
       i < sizeof(readonly_paths) / sizeof(readonly_paths[0]); i++)
    add_path_rule(ruleset_fd, readonly_paths[i], read, 0);

  add_path_rule(ruleset_fd, cwd, handled, 1);
  for (size_t i = 0; i < extra_rw_count; i++)
    add_path_rule(ruleset_fd, extra_rw[i], handled, 1);

  if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) < 0)
    fail("no_new_privs");
  if (landlock_restrict_self_call(ruleset_fd, 0) < 0)
    fail("restrict_self");
  close(ruleset_fd);

  execvp(argv[command_index], &argv[command_index]);
  fail("exec");
  return EXIT_SANDBOX_FAILURE;
}
