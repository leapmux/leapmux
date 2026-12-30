package procutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/sys/unix"
)

func TestDarwinLiveProcessDuringExit(t *testing.T) {
	t.Parallel()
	// The same runnable state (SRUN) and start time can appear on both
	// sides of NOTE_EXIT. Only the P_WEXIT bit differs in these records.
	proc := unix.ExternProc{P_stat: 2, P_flag: 0x4004}
	proc.P_starttime = unix.Timeval{Sec: 12, Usec: 345}
	assert.Equal(t, LiveProcessInfo{Alive: true, StartToken: 12_000_345}, darwinLiveProcess(&proc))
	proc.P_flag = 0x6004
	assert.Equal(t, LiveProcessInfo{}, darwinLiveProcess(&proc))

	// Without a usable start time the exit flag still decides liveness.
	proc.P_starttime = unix.Timeval{}
	assert.Equal(t, LiveProcessInfo{}, darwinLiveProcess(&proc))
	proc.P_flag = 0
	assert.Equal(t, LiveProcessInfo{Alive: true}, darwinLiveProcess(&proc))
	proc.P_stat = darwinSZOMB
	assert.Equal(t, LiveProcessInfo{}, darwinLiveProcess(&proc))
}
