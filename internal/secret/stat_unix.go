//go:build linux || darwin
// +build linux darwin

package secret

import "golang.org/x/sys/unix"

func statUID(st *unix.Stat_t) uint32 { return st.Uid }

func statNlink(st *unix.Stat_t) uint64 { return uint64(st.Nlink) }

// statMode returns the raw st_mode (type + permission bits).
func statMode(st *unix.Stat_t) uint32 { return uint32(st.Mode) }
