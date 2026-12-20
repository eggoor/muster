//go:build windows

package secret

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"unsafe"

	"github.com/eggoor/muster/internal/config"
)

const (
	credTypeGeneric  = 1
	credPersistLocal = 2
	errCredNotFound  = syscall.Errno(1168) // ERROR_NOT_FOUND
)

var (
	advapi32       = syscall.NewLazyDLL("advapi32.dll")
	procCredReadW  = advapi32.NewProc("CredReadW")
	procCredWriteW = advapi32.NewProc("CredWriteW")
	procCredFree   = advapi32.NewProc("CredFree")
)

type credentialW struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        syscall.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

type windowsStore struct {
	specs    map[string]config.SecretSpec
	username func() string
}

func newOSStore(specs map[string]config.SecretSpec, _ runner, _ lookPather, username func() string) osStore {
	return &windowsStore{specs: specs, username: username}
}

func (s *windowsStore) spec(name string) config.SecretSpec {
	if s.specs == nil {
		return config.SecretSpec{}
	}
	return s.specs[name]
}

func (s *windowsStore) target(name string) string {
	return windowsTarget(s.spec(name), name)
}

func (s *windowsStore) user() string {
	if s.username != nil {
		if v := strings.TrimSpace(s.username()); v != "" {
			return v
		}
	}
	return "user"
}

func (s *windowsStore) get(name string) (string, error) {
	target := utf16Encode(s.target(name))
	var pcred *credentialW
	r1, _, err := procCredReadW.Call(
		uintptr(unsafe.Pointer(utf16Ptr(target))),
		uintptr(credTypeGeneric),
		0,
		uintptr(unsafe.Pointer(&pcred)),
	)
	if r1 == 0 {
		if errors.Is(err, errCredNotFound) {
			return "", fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		// Do not include err details that might be unexpected; but also err
		// here is the syscall errno, not secret material.
		return "", fmt.Errorf("read windows credential: %w", err)
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(pcred)))

	blob := credBlobBytes(pcred)
	return string(blob), nil
}

func (s *windowsStore) set(name string, value []byte) error {
	target := utf16Encode(s.target(name))
	user := utf16Encode(s.user())
	var blobPtr *byte
	if len(value) > 0 {
		blobPtr = &value[0]
	}
	cred := credentialW{
		Type:               credTypeGeneric,
		TargetName:         utf16Ptr(target),
		CredentialBlobSize: uint32(len(value)),
		CredentialBlob:     blobPtr,
		Persist:            credPersistLocal,
		UserName:           utf16Ptr(user),
	}
	r1, _, err := procCredWriteW.Call(
		uintptr(unsafe.Pointer(&cred)),
		0,
	)
	if r1 == 0 {
		return fmt.Errorf("write windows credential: %w", err)
	}
	return nil
}

func (s *windowsStore) where(name string) string {
	return "Windows Credential Manager target " + s.target(name)
}

func credBlobBytes(c *credentialW) []byte {
	if c == nil || c.CredentialBlobSize == 0 || c.CredentialBlob == nil {
		return nil
	}
	n := int(c.CredentialBlobSize)
	out := make([]byte, n)
	src := unsafe.Slice(c.CredentialBlob, n)
	copy(out, src)
	return out
}
