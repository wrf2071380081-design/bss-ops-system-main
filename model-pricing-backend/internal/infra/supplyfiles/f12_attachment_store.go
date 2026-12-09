package supplyfiles

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/richardlehane/mscfb"

	"model_bss/internal/domain/supply"
)

type f12AttachmentManifest struct {
	ID          string `json:"file_id"`
	SubjectType string `json:"subject_type"`
	SubjectID   string `json:"subject_id"`
	Purpose     string `json:"purpose"`
	Name        string `json:"file_name"`
	ContentType string `json:"content_type"`
	UploadedBy  string `json:"uploaded_by"`
	Size        int    `json:"size"`
}

// F12AttachmentFileStore keeps contract and credit documents in a private
// directory. The opaque ID and immutable manifest contain no filesystem path.
type F12AttachmentFileStore struct{ root string }

func NewF12AttachmentFileStore(root string) (*F12AttachmentFileStore, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("F12 attachment storage root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("F12 attachment storage root must be a real directory")
	}
	if err := os.Chmod(abs, 0o700); err != nil {
		return nil, err
	}
	return &F12AttachmentFileStore{root: abs}, nil
}

// pathOf 把 ref（含 "/"）映射到本地绝对路径，并挡住路径穿越：
// 只接受新格式（contracts/YYYY/MM/<hex>[.<ext>]），clean 之后必须仍在 root 下。
func (s *F12AttachmentFileStore) pathOf(ref string) string {
	clean := filepath.Clean(filepath.Join(s.root, filepath.FromSlash(ref)))
	if rel, err := filepath.Rel(s.root, clean); err != nil || strings.HasPrefix(rel, "..") {
		return filepath.Join(s.root, "__invalid__")
	}
	return clean
}

func (s *F12AttachmentFileStore) Save(ctx context.Context, subjectType, subjectID, purpose, uploadedBy, name string, content []byte) (*supply.F12AttachmentContent, error) {
	if s == nil || s.root == "" {
		return nil, supply.ErrDependencyUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validF12FileIdentity(subjectType, subjectID, purpose, uploadedBy) || len(content) == 0 || len(content) > supply.F12AttachmentMaxFileBytes {
		return nil, &supply.FieldError{Path: "file", Reason: "invalid F12 attachment metadata or size"}
	}
	cleanName, contentType, err := validateF12AttachmentFile(name, content)
	if err != nil {
		return nil, err
	}
	// 新 key：contracts/YYYY/MM/<32hex><ext>（path 式，可读；不含原文件名）。
	ref, err := newF12AttachmentRef(time.Now(), filepath.Ext(cleanName))
	if err != nil {
		return nil, err
	}
	manifest := f12AttachmentManifest{ID: ref, SubjectType: subjectType, SubjectID: subjectID, Purpose: purpose, Name: cleanName, ContentType: contentType, UploadedBy: uploadedBy, Size: len(content)}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	blobPath, manifestPath := s.pathOf(ref), s.pathOf(f12ManifestKey(ref))
	if err := os.MkdirAll(filepath.Dir(blobPath), 0o700); err != nil {
		return nil, err
	}
	if err := writeExclusive(blobPath, content); err != nil {
		_ = os.Remove(blobPath)
		return nil, err
	}
	if err := writeExclusive(manifestPath, encoded); err != nil {
		_ = os.Remove(blobPath)
		_ = os.Remove(manifestPath)
		return nil, err
	}
	return &supply.F12AttachmentContent{F12AttachmentMetadata: f12ManifestMetadata(manifest), Content: append([]byte(nil), content...)}, nil
}

func (s *F12AttachmentFileStore) Open(ctx context.Context, ref string) (*supply.F12AttachmentContent, error) {
	if s == nil || s.root == "" {
		return nil, supply.ErrDependencyUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validF12AttachmentRef(ref) {
		return nil, supply.ErrNotFound
	}
	blob, err := readPrivateAttachmentFile(s.pathOf(ref), supply.F12AttachmentMaxFileBytes)
	if err != nil {
		return nil, supply.ErrNotFound
	}
	manifestBytes, err := readPrivateAttachmentFile(s.pathOf(f12ManifestKey(ref)), 4096)
	if err != nil {
		return nil, supply.ErrReadContract
	}
	var manifest f12AttachmentManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil || manifest.ID != ref || !validF12FileIdentity(manifest.SubjectType, manifest.SubjectID, manifest.Purpose, manifest.UploadedBy) || manifest.Size != len(blob) {
		return nil, supply.ErrReadContract
	}
	cleanName, contentType, err := validateF12AttachmentFile(manifest.Name, blob)
	if err != nil || cleanName != manifest.Name || contentType != manifest.ContentType || len(blob) == 0 || len(blob) > supply.F12AttachmentMaxFileBytes {
		return nil, supply.ErrReadContract
	}
	return &supply.F12AttachmentContent{F12AttachmentMetadata: f12ManifestMetadata(manifest), Content: blob}, nil
}

func readPrivateAttachmentFile(path string, maxBytes int64) ([]byte, error) {
	pathInfo, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !pathInfo.Mode().IsRegular() {
		return nil, errors.New("stored attachment file has invalid type")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(pathInfo, info) || info.Size() < 0 || info.Size() > maxBytes {
		return nil, errors.New("stored attachment file has invalid type or size")
	}
	content, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > maxBytes {
		return nil, errors.New("stored attachment file exceeds size limit")
	}
	return content, nil
}

func (s *F12AttachmentFileStore) Delete(ctx context.Context, ref string) error {
	if s == nil || s.root == "" {
		return supply.ErrDependencyUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validF12AttachmentRef(ref) {
		return supply.ErrNotFound
	}
	var errs []error
	for _, target := range []string{ref, f12ManifestKey(ref)} {
		if err := os.Remove(s.pathOf(target)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *F12AttachmentFileStore) Verify(ctx context.Context, ref, subjectType, subjectID, purpose, uploadedBy string) error {
	file, err := s.Open(ctx, ref)
	if err != nil {
		if errors.Is(err, supply.ErrNotFound) {
			return supply.ErrForbidden
		}
		return supply.ErrDependencyUnavailable
	}
	if file.SubjectType != subjectType || file.SubjectID != subjectID || file.Purpose != purpose || uploadedBy != "" && file.UploadedBy != uploadedBy {
		return supply.ErrForbidden
	}
	return nil
}

// ListBefore returns opaque IDs for older-than-cutoff regular blob files,
// including blobs left behind before their manifest was written. Callers must
// verify database references before deleting any returned file.
func (s *F12AttachmentFileStore) ListBefore(ctx context.Context, cutoff time.Time) ([]supply.F12AttachmentMetadata, error) {
	if s == nil || s.root == "" || cutoff.IsZero() {
		return nil, supply.ErrDependencyUnavailable
	}
	// 扫 contracts/ 前缀（含年/月子目录），把 rel path 当 ref 返回。
	files := make([]supply.F12AttachmentMetadata, 0)
	root := filepath.Join(s.root, filepath.FromSlash(strings.TrimSuffix(f12ContractsPrefix, "/")))
	err := filepath.WalkDir(root, func(p string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() || strings.HasSuffix(entry.Name(), ".json") {
			return nil
		}
		rel, relErr := filepath.Rel(s.root, p)
		if relErr != nil {
			return relErr
		}
		ref := filepath.ToSlash(rel)
		if !validF12AttachmentRef(ref) {
			return nil
		}
		info, statErr := entry.Info()
		if statErr != nil || !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) || info.Size() <= 0 || info.Size() > supply.F12AttachmentMaxFileBytes {
			return nil
		}
		// 数据库引用检查在 F12AttachmentService 做；这里只给出候选。
		files = append(files, supply.F12AttachmentMetadata{ID: ref})
		return nil
	})
	if err != nil {
		return nil, supply.ErrDependencyUnavailable
	}
	return files, nil
}

func f12ManifestMetadata(value f12AttachmentManifest) supply.F12AttachmentMetadata {
	return supply.F12AttachmentMetadata{ID: value.ID, SubjectType: value.SubjectType, SubjectID: value.SubjectID, Purpose: value.Purpose, Name: value.Name, ContentType: value.ContentType, UploadedBy: value.UploadedBy, Size: value.Size}
}

func validF12FileIdentity(subjectType, subjectID, purpose, actorID string) bool {
	return (subjectType == "SUPPLIER" || subjectType == "CUSTOMER") && positiveBigint(subjectID) && positiveBigint(actorID) && (purpose == "CONTRACT" || purpose == "CREDIT")
}

func positiveBigint(value string) bool {
	parsed, err := strconv.ParseInt(value, 10, 64)
	return err == nil && parsed > 0 && strconv.FormatInt(parsed, 10) == value
}

func validateF12AttachmentFile(name string, content []byte) (string, string, error) {
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, `/\\`) || len([]rune(name)) > 128 {
		return "", "", &supply.FieldError{Path: "file_name", Reason: "invalid attachment file name"}
	}
	for _, char := range name {
		if unicode.IsControl(char) {
			return "", "", &supply.FieldError{Path: "file_name", Reason: "invalid attachment file name"}
		}
	}
	var expected string
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf":
		expected = "application/pdf"
	case ".png":
		expected = "image/png"
	case ".jpg", ".jpeg":
		expected = "image/jpeg"
	case ".doc":
		if isLegacyWordDocument(content) {
			return name, "application/msword", nil
		}
		return "", "", &supply.FieldError{Path: "file", Reason: "file content does not match its extension"}
	case ".docx":
		if isWordDocumentPackage(content) {
			return name, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", nil
		}
		return "", "", &supply.FieldError{Path: "file", Reason: "file content does not match its extension"}
	default:
		return "", "", &supply.FieldError{Path: "file", Reason: "only DOC, DOCX, PDF, PNG and JPEG are accepted"}
	}
	if len(content) < 8 {
		return "", "", &supply.FieldError{Path: "file", Reason: "invalid attachment content"}
	}
	detected := http.DetectContentType(content[:min(len(content), 512)])
	if !strings.HasPrefix(detected, expected) {
		return "", "", &supply.FieldError{Path: "file", Reason: "file content does not match its extension"}
	}
	return name, expected, nil
}

func isLegacyWordDocument(content []byte) bool {
	doc, err := mscfb.New(bytes.NewReader(content))
	if err != nil {
		return false
	}
	for entry, err := doc.Next(); err == nil; entry, err = doc.Next() {
		if len(entry.Path) == 0 && entry.Name == "WordDocument" {
			// Word 97–2003 的 FIB 以 0xA5EC 开头，用来区分其他 OLE 文件。
			var signature [2]byte
			_, err := io.ReadFull(entry, signature[:])
			return err == nil && signature == [2]byte{0xec, 0xa5}
		}
	}
	return false
}

func isWordDocumentPackage(content []byte) bool {
	pkg, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return false
	}
	var hasContentTypes, hasDocument bool
	for _, entry := range pkg.File {
		if entry.UncompressedSize64 == 0 || entry.FileInfo().IsDir() {
			continue
		}
		switch entry.Name {
		case "[Content_Types].xml":
			hasContentTypes = true
		case "word/document.xml":
			hasDocument = true
		}
	}
	return hasContentTypes && hasDocument
}
