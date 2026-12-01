package cli

import (
	"os"
	"syscall"
)

// fsctlSetSparse is FSCTL_SET_SPARSE, which marks an NTFS file sparse.
const fsctlSetSparse = 0x000900c4

// makeSparse marks file sparse, so that growing it with Truncate leaves a
// hole, as truncate(1) does on Linux. NTFS otherwise allocates every byte:
// the 16 GB disk of testdata/disk.toml failed there for want of space.
func makeSparse(file *os.File) error {
	var bytesReturned uint32
	return syscall.DeviceIoControl(syscall.Handle(file.Fd()), fsctlSetSparse, nil, 0, nil, 0, &bytesReturned, nil)
}
