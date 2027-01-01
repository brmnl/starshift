package systrace

import "syscall"

// The numbers of system calls that the package syscall does not name.
const (
	sysRenameat2 = 316
	sysExecveat  = 322
)

// olderCalls returns the system calls that exist on this architecture
// beside the ones with a folder.
func olderCalls() map[int]call {
	return map[int]call{
		syscall.SYS_OPEN:      {form: formOpen, folder: -1, flags: 1},
		syscall.SYS_CREAT:     {form: formChange, folder: -1},
		syscall.SYS_MKDIR:     {form: formChange, folder: -1},
		syscall.SYS_MKNOD:     {form: formChange, folder: -1},
		syscall.SYS_RMDIR:     {form: formChange, folder: -1},
		syscall.SYS_UNLINK:    {form: formChange, folder: -1},
		syscall.SYS_SYMLINK:   {form: formChange, folder: -1, name: 1},
		syscall.SYS_LINK:      {form: formChange, folder: -1, name: 1},
		syscall.SYS_RENAME:    {form: formChange, folder: -1, name: 1},
		syscall.SYS_CHMOD:     {form: formChange, folder: -1},
		syscall.SYS_CHOWN:     {form: formChange, folder: -1},
		syscall.SYS_LCHOWN:    {form: formChange, folder: -1},
		syscall.SYS_UTIME:     {form: formChange, folder: -1},
		syscall.SYS_UTIMES:    {form: formChange, folder: -1},
		syscall.SYS_FUTIMESAT: {form: formChange, folder: 0, name: 1},
	}
}
