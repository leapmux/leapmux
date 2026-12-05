package procutil

import (
	"syscall"

	"github.com/ebitengine/purego"
)

func raiseHangUpOnCurrentThread() bool {
	self, err := purego.Dlsym(purego.RTLD_DEFAULT, "pthread_self")
	if err != nil {
		return false
	}
	kill, err := purego.Dlsym(purego.RTLD_DEFAULT, "pthread_kill")
	if err != nil {
		return false
	}
	var pthreadSelf func() uintptr
	var pthreadKill func(uintptr, int32) int32
	purego.RegisterFunc(&pthreadSelf, self)
	purego.RegisterFunc(&pthreadKill, kill)
	return pthreadKill(pthreadSelf(), int32(syscall.SIGHUP)) == 0
}
