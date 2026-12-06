package main

import (
	"os"
	"strings"
)

// orphanCleanupEnabled 决定启动时是否清理「库里没有引用」的附件文件。
//
// 为什么默认关闭（2026-12-07 事故）：
//   - 本地 data/attachments 下 4 组合同附件在起服务时被删。它们对应的 contract 行
//     在 12-04 清库时已经没了，于是按「库里没引用 = 孤儿」被删；文件实际只在 git 里，
//     靠 git checkout 才救回来。
//   - 库回滚、换库、恢复备份都会让真文件瞬间失去引用，启动期自动删是不可逆的，
//     也没有任何审计入口。生产环境每次重启都可能丢附件。
//
// 需要清理时显式打开：MODEL_BSS_ORPHAN_CLEANUP=1，并先核对库里到底有没有引用。
func orphanCleanupEnabled() bool {
	value := strings.TrimSpace(os.Getenv("MODEL_BSS_ORPHAN_CLEANUP"))
	return value == "1" || strings.EqualFold(value, "true")
}
