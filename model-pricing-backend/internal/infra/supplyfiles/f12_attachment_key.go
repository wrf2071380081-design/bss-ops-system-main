package supplyfiles

// F12（合同与授信）附件的新标识格式（2026-12-09）。
//
// 旧格式是不透明引用（f12 前缀 + 32 位 hex）；新格式是**可读的 path 式 key**：
//
//	contracts/2026/12/3f2a9c41e8b74d6fa1c2d3e4f5a6b7c8.pdf
//
// 规则：
//   - 前缀固定 contracts/（合同与授信附件统一放这里）；
//   - 年月取上传时间（UTC）；
//   - 文件名是 32 位随机 hex + 原扩展名（**不用原文件名**：中文/特殊字符/路径穿越都不进 key）；
//   - 扩展名从已校验的原文件名推（pdf/docx/doc/png/jpg/jpeg），推不出来就不带扩展名。
//
// 数据口径（2026-12-09 用户明确）：COS 与库里的合同附件都是测试假数据、可以清，
// 因此**不保留旧格式的兼容分支**——留着就是以后没人敢删的死代码。
//
// 对象结构不变：blob 就存在 key 本身，清单（元数据 JSON）存在 `<key>.json`。

import (
	"crypto/rand"
	"encoding/hex"
	"path"
	"regexp"
	"strings"
	"time"
)

// f12AttachmentRefPattern 是新 key 的唯一合法形状。
// 扩展名限制成 1–8 位小写字母数字，避免把奇怪的东西拼进对象名。
var f12AttachmentRefPattern = regexp.MustCompile(`^contracts/\d{4}/\d{2}/[a-f0-9]{32}(\.(pdf|doc|docx|png|jpe?g))?$`)

// f12AllowedExt 是能进 key 的扩展名（与 validateF12AttachmentFile 接受的类型一致）。
// 只白名单，不"任意字母数字"：对象名会直接出现在 URL 与日志里，不该出现奇怪后缀。
var f12AllowedExt = map[string]bool{".pdf": true, ".doc": true, ".docx": true, ".png": true, ".jpg": true, ".jpeg": true}

// f12ContractsPrefix 是对象存储里合同附件的目录前缀。
const f12ContractsPrefix = "contracts/"

// validF12AttachmentRef 判断一个引用是否是新格式（读路径的唯一入口）。
func validF12AttachmentRef(ref string) bool {
	return f12AttachmentRefPattern.MatchString(strings.TrimSpace(ref))
}

// newF12AttachmentRef 生成一个新 key：contracts/YYYY/MM/<32hex><ext>。
func newF12AttachmentRef(now time.Time, ext string) (string, error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	ext = strings.ToLower(strings.TrimSpace(ext))
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	if !f12AllowedExt[ext] {
		ext = ""
	}
	utc := now.UTC()
	return path.Join(f12ContractsPrefix, utc.Format("2006"), utc.Format("01"), hex.EncodeToString(token[:])+ext), nil
}

// f12ManifestKey 是清单对象名：与 blob 同 key，加 .json 后缀。
func f12ManifestKey(ref string) string { return ref + ".json" }
