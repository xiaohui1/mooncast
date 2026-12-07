package domain

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type ErrorCode string

const (
	CodeInternal         ErrorCode = "internal"
	CodeValidation       ErrorCode = "validation"
	CodeNotFound         ErrorCode = "not_found"
	CodeAuthExpired      ErrorCode = "auth_expired"
	CodePermissionDenied ErrorCode = "permission_denied"
	CodeDriverError      ErrorCode = "driver_error"
	CodeNotImplement     ErrorCode = "not_implemented"
)

type AppError struct {
	Code    ErrorCode
	Message string
	Err     error
}

func (e *AppError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return string(e.Code)
}

func (e *AppError) Unwrap() error { return e.Err }

func Errorf(code ErrorCode, format string, args ...any) error {
	return &AppError{Code: code, Message: fmt.Sprintf(format, args...)}
}

func Errf(code ErrorCode) error {
	return &AppError{Code: code, Message: string(code)}
}

func Wrap(code ErrorCode, err error) error {
	if err == nil {
		return nil
	}
	var ae *AppError
	if errors.As(err, &ae) {
		return err
	}
	return &AppError{Code: code, Message: err.Error(), Err: err}
}

func AsAppError(err error) (*AppError, bool) {
	var ae *AppError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

func IsAuthExpiredError(err error) bool {
	ae, ok := AsAppError(err)
	return ok && ae.Code == CodeAuthExpired
}

type IDKind string

const IDStable IDKind = "stable"

type FileItem struct {
	ID       string    `json:"id"`
	ParentID string    `json:"parent_id,omitempty"`
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	IsDir    bool      `json:"is_dir"`
	ModTime  time.Time `json:"mod_time,omitempty"`
	IDKind   IDKind    `json:"id_kind,omitempty"`
}

type DownloadMode string

const (
	DownloadRedirect DownloadMode = "redirect"
	DownloadProxy    DownloadMode = "proxy"
)

type DownloadInfo struct {
	URL        string       `json:"url"`
	Headers    http.Header  `json:"headers,omitempty"`
	Mode       DownloadMode `json:"mode"`
	Expiration time.Duration
	Size       int64  `json:"size"`
	FileName   string `json:"file_name"`
}

type AccountProfile struct {
	UserID     string `json:"user_id"`
	Nickname   string `json:"nickname"`
	Membership string `json:"membership"`
	UsedBytes  int64  `json:"used_bytes"`
	TotalBytes int64  `json:"total_bytes"`
}

const (
	QuarkTVResolutionAuto   = "auto"
	QuarkTVResolution4K     = "4k"
	QuarkTVResolution2K     = "2k"
	QuarkTVResolutionSuper  = "super"
	QuarkTVResolutionHigh   = "high"
	QuarkTVResolutionNormal = "normal"
	QuarkTVResolutionLow    = "low"
)

func NormalizeQuarkTVResolution(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "auto":
		return QuarkTVResolution4K
	case "4k", "uhd", "2160p", "2160":
		return QuarkTVResolution4K
	case "2k", "qhd", "1440p", "1440":
		return QuarkTVResolution2K
	case "super", "1080p", "1080", "fhd":
		return QuarkTVResolutionSuper
	case "high", "720p", "720":
		return QuarkTVResolutionHigh
	case "normal", "480p", "480":
		return QuarkTVResolutionNormal
	case "low", "360p", "360":
		return QuarkTVResolutionLow
	default:
		return QuarkTVResolution4K
	}
}
