//go:build !linux && !darwin && !windows

package backup

// 不知道怎么查剩余空间的系统：不提前检查，写满了会报错并清掉半成品。
func freeSpace(string) (uint64, bool) { return 0, false }
