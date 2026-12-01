package testplatform

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// TargetFingerprint 计算「测试目标」的指纹（Q6 决策）。
//
// 参与计算的只有"测的是什么"：
//   - 标准模型 ID
//   - 接口模型名（供应商自己的模型标识）
//   - 测试地址
//   - 凭据（用密文，不用明文——加密带随机 nonce，同一 Key 只写一次，密文稳定）
//   - 接口协议签名（任务 23：选了哪些协议、各自走什么路径）
//
// 刻意不含采购系数与报价：改价不代表测试目标变了，否则供应商每改一次价都要重测。
//
// 入参统一做 trim/小写归一，避免大小写或尾部斜杠造成"假失效"。
//
// ⚠️ protocolSignature 由 ProtocolSignature 计算，**空选择必须传 "default"**，
// 不要传空串：空串会让"没选协议"和"签名算出来是空"两件事在哈希里撞在一起。
// 加这个入参（任务 23）意味着算法变了，上线后**存量证据会失效一次**，这是正确行为
// （协议选择变了，目标确实变了），不是回归。
func TargetFingerprint(standardModelID int64, supplierModelName, baseURL, credentialRef, protocolSignature string) string {
	signature := strings.TrimSpace(protocolSignature)
	if signature == "" {
		// 兜底：调用方漏传时按"平台默认"处理，而不是让签名空着参与哈希。
		signature = ProtocolSignatureEmpty
	}
	parts := []string{
		strconv.FormatInt(standardModelID, 10),
		strings.ToLower(strings.TrimSpace(supplierModelName)),
		strings.TrimRight(strings.ToLower(strings.TrimSpace(baseURL)), "/"),
		strings.TrimSpace(credentialRef),
		signature,
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}
