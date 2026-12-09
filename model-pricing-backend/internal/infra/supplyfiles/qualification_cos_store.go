package supplyfiles

// 供应商资质文件的 COS 版存储（2026-12-09）。
//
// 语义与本地版 QualificationFileStore 完全一致（同一个 squal:v1:<hex> 引用、
// 同样的 <key>.blob + <key>.json 两个对象、同样的内容/元数据互相校验），
// 只是对象放在 COS 上、前缀 licenses/ ——这样从本地迁到 COS 不需要改数据库里的 file_id。
//
// 为什么保持"两个对象"而不是单对象：读取方（后端下载、孤儿清理）都按这个结构写的，
// 改成单对象要把读取与清理一起动，收益只是省一个 PUT，不值。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

// QualificationCOSFileStore 把资质文件写到 COS。
type QualificationCOSFileStore struct {
	objects *COSObjectStore
}

// NewQualificationCOSFileStore 构造。objects 为空时不可用（调用方应退回本地）。
func NewQualificationCOSFileStore(objects *COSObjectStore) (*QualificationCOSFileStore, error) {
	if objects == nil {
		return nil, errors.New("qualification COS storage requires an object store")
	}
	return &QualificationCOSFileStore{objects: objects}, nil
}

// qualificationKeyPrefix 与营业执照共用一个前缀（需求：licenses/）。
const qualificationKeyPrefix = "licenses/"

func qualificationObjectKeys(key string) (blobKey, metaKey string) {
	return qualificationKeyPrefix + key + ".blob", qualificationKeyPrefix + key + ".json"
}

func (s *QualificationCOSFileStore) Save(ctx context.Context, name string, content []byte) (*QualificationFile, error) {
	if s == nil || s.objects == nil {
		return nil, errors.New("qualification file storage is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(content) == 0 || len(content) > QualificationFileMaxBytes {
		return nil, errors.New("qualification file size must be between 1 byte and 2 MiB")
	}
	cleanName, contentType, err := validateQualificationFile(name, content)
	if err != nil {
		return nil, err
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	key := hex.EncodeToString(token[:])
	blobKey, metaKey := qualificationObjectKeys(key)
	metadata, err := json.Marshal(qualificationFileMetadata{Name: cleanName, ContentType: contentType})
	if err != nil {
		return nil, err
	}
	if err := s.objects.Put(ctx, blobKey, content, contentType); err != nil {
		return nil, err
	}
	if err := s.objects.Put(ctx, metaKey, metadata, "application/json"); err != nil {
		// 元数据没写成功：把刚写的 blob 删掉，避免桶里留半份。
		_ = s.objects.Delete(ctx, blobKey)
		return nil, err
	}
	return &QualificationFile{ID: "squal:v1:" + key, Name: cleanName, ContentType: contentType, Size: len(content)}, nil
}

func (s *QualificationCOSFileStore) Open(ctx context.Context, ref string) (*QualificationFile, error) {
	if s == nil || s.objects == nil {
		return nil, errors.New("qualification file storage is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	match := qualificationFileID.FindStringSubmatch(ref)
	if len(match) != 2 {
		return nil, errors.New("invalid qualification file reference")
	}
	blobKey, metaKey := qualificationObjectKeys(match[1])
	blob, err := s.objects.Get(ctx, blobKey)
	if err != nil {
		return nil, err
	}
	if len(blob) == 0 || len(blob) > QualificationFileMaxBytes {
		return nil, errors.New("stored qualification file has invalid size")
	}
	metadataBytes, err := s.objects.Get(ctx, metaKey)
	if err != nil {
		return nil, err
	}
	var metadata qualificationFileMetadata
	if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
		return nil, errors.New("stored qualification file metadata is invalid")
	}
	cleanName, contentType, err := validateQualificationFile(metadata.Name, blob)
	if err != nil || cleanName != metadata.Name || contentType != metadata.ContentType {
		return nil, errors.New("stored qualification file content does not match its metadata")
	}
	return &QualificationFile{ID: ref, Name: cleanName, ContentType: contentType, Size: len(blob), Content: blob}, nil
}

func (s *QualificationCOSFileStore) Delete(ctx context.Context, ref string) error {
	if s == nil || s.objects == nil {
		return errors.New("qualification file storage is unavailable")
	}
	match := qualificationFileID.FindStringSubmatch(ref)
	if len(match) != 2 {
		return errors.New("invalid qualification file reference")
	}
	blobKey, metaKey := qualificationObjectKeys(match[1])
	return errors.Join(ignoreMissing(s.objects.Delete(ctx, blobKey)), ignoreMissing(s.objects.Delete(ctx, metaKey)))
}

// ignoreMissing 把"对象不存在"当成删除成功（幂等）。
func ignoreMissing(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "nosuchkey") || strings.Contains(msg, "404") {
		return nil
	}
	return err
}
