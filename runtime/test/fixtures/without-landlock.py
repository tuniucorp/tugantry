"""仅供 Linux 验收：让本进程及后代的 Landlock 调用固定返回 ENOSYS。"""
import ctypes
import errno
import os
import platform
import sys

if platform.system() != "Linux" or platform.machine() not in ("x86_64", "aarch64"):
    raise SystemExit("requires native Linux x86_64 or aarch64")
if len(sys.argv) < 2:
    raise SystemExit("usage: without-landlock.py PROGRAM [ARG...]")


class Filter(ctypes.Structure):
    _fields_ = [("code", ctypes.c_ushort), ("jt", ctypes.c_ubyte),
                ("jf", ctypes.c_ubyte), ("k", ctypes.c_uint)]


class Program(ctypes.Structure):
    _fields_ = [("length", ctypes.c_ushort), ("filter", ctypes.POINTER(Filter))]


# Linux x86_64 and asm-generic allocate these three syscalls at 444..446.
instructions = [Filter(0x20, 0, 0, 0)]  # BPF_LD | BPF_W | BPF_ABS: syscall nr
for number in (444, 445, 446):
    instructions += [Filter(0x15, 0, 1, number),
                     Filter(0x06, 0, 0, 0x00050000 | errno.ENOSYS)]
instructions.append(Filter(0x06, 0, 0, 0x7fff0000))  # SECCOMP_RET_ALLOW
filters = (Filter * len(instructions))(*instructions)
program = Program(len(filters), filters)
libc = ctypes.CDLL(None, use_errno=True)
if libc.prctl(38, 1, 0, 0, 0) != 0:  # PR_SET_NO_NEW_PRIVS
    raise OSError(ctypes.get_errno(), "set_no_new_privs")
if libc.prctl(22, 2, ctypes.byref(program), 0, 0) != 0:  # PR_SET_SECCOMP
    raise OSError(ctypes.get_errno(), "install_landlock_denial")
ctypes.set_errno(0)
assert libc.syscall(444, 0, 0, 1) == -1 and ctypes.get_errno() == errno.ENOSYS
os.execvp(sys.argv[1], sys.argv[1:])
