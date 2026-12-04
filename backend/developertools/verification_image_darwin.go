package developertools

import (
	"context"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

type darwinCodeSigning struct {
	createURL         func(uintptr, []byte, int, bool) uintptr
	createNumber      func(uintptr, int32, *int64) uintptr
	createDictionary  func(uintptr, *uintptr, *uintptr, int, uintptr, uintptr) uintptr
	dictionaryValue   func(uintptr, uintptr) uintptr
	dataLength        func(uintptr) int
	dataBytes         func(uintptr) *byte
	createString      func(uintptr, string, uint32) uintptr
	release           func(uintptr)
	staticCode        func(uintptr, uint32, *uintptr) int32
	staticCodeAt      func(uintptr, uint32, uintptr, *uintptr) int32
	signingInfo       func(uintptr, uint32, *uintptr) int32
	createRequirement func(uintptr, uint32, *uintptr) int32
	guest             func(uintptr, uintptr, uint32, *uintptr) int32
	checkValidity     func(uintptr, uint32, uintptr) int32
	uniqueHashKey     uintptr
	architectureKey   uintptr
	pidKey            uintptr
	processInfo       func(int32, int32, uint64, []byte, int32) int32
}

var loadDarwinCodeSigning = sync.OnceValues(func() (darwinCodeSigning, error) {
	var api darwinCodeSigning
	security, err := purego.Dlopen("/System/Library/Frameworks/Security.framework/Security", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return api, err
	}
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return api, err
	}
	for _, binding := range []struct {
		handle uintptr
		name   string
		target any
	}{
		{cf, "CFURLCreateFromFileSystemRepresentation", &api.createURL},
		{cf, "CFNumberCreate", &api.createNumber},
		{cf, "CFDictionaryCreate", &api.createDictionary},
		{cf, "CFDictionaryGetValue", &api.dictionaryValue},
		{cf, "CFDataGetLength", &api.dataLength},
		{cf, "CFDataGetBytePtr", &api.dataBytes},
		{cf, "CFStringCreateWithCString", &api.createString},
		{cf, "CFRelease", &api.release},
		{security, "SecStaticCodeCreateWithPath", &api.staticCode},
		{security, "SecStaticCodeCreateWithPathAndAttributes", &api.staticCodeAt},
		{security, "SecCodeCopySigningInformation", &api.signingInfo},
		{security, "SecRequirementCreateWithString", &api.createRequirement},
		{security, "SecCodeCopyGuestWithAttributes", &api.guest},
		{security, "SecCodeCheckValidity", &api.checkValidity},
		{purego.RTLD_DEFAULT, "proc_pidinfo", &api.processInfo},
	} {
		symbol, err := purego.Dlsym(binding.handle, binding.name)
		if err != nil {
			return api, err
		}
		purego.RegisterFunc(binding.target, symbol)
	}
	for _, key := range []struct {
		name string
		dest *uintptr
	}{
		{"kSecCodeInfoUnique", &api.uniqueHashKey},
		{"kSecCodeAttributeUniversalFileOffset", &api.architectureKey},
		{"kSecGuestAttributePid", &api.pidKey},
	} {
		symbol, err := purego.Dlsym(security, key.name)
		if err != nil {
			return api, err
		}
		// dlsym returns the address of the framework's exported CFStringRef.
		*key.dest = **(**uintptr)(unsafe.Pointer(&symbol))
	}
	return api, nil
})

type darwinVerificationImage struct {
	stat        unix.Stat_t
	requirement string
}

func inspectDarwinVerificationImage(ctx context.Context, file *os.File, reviewedHash string) (darwinVerificationImage, error) {
	var image darwinVerificationImage
	if err := unix.Fstat(int(file.Fd()), &image.stat); err != nil {
		return image, err
	}
	if image.stat.Mode&unix.S_IFMT != unix.S_IFREG || image.stat.Mode&(unix.S_ISUID|unix.S_ISGID) != 0 {
		return image, errVerificationImageUnprovable
	}
	// Security.framework takes a path for static inspection. Hash the same
	// private snapshot that supplies the signatures. Only the installed file
	// is executed, so the original dyld and package paths stay available.
	dir, err := os.MkdirTemp("", "leapmux-verify-image-")
	if err != nil {
		return image, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	snapshot, err := os.OpenFile(filepath.Join(dir, "image"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return image, err
	}
	defer func() { _ = snapshot.Close() }()
	digest := sha256.New()
	reader := io.NewSectionReader(file, 0, image.stat.Size)
	buf := make([]byte, 64<<10)
	writer := io.MultiWriter(snapshot, digest)
	for {
		if err := ctx.Err(); err != nil {
			return image, err
		}
		n, readErr := reader.Read(buf)
		if _, err := writer.Write(buf[:n]); err != nil {
			return image, err
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return image, readErr
		}
	}
	if reviewedHash != "" && hex.EncodeToString(digest.Sum(nil)) != reviewedHash {
		return image, ErrReviewChanged
	}
	if err := image.checkFile(file); err != nil {
		return image, err
	}
	offsets, err := darwinExecutableSlices(snapshot)
	if err != nil {
		return image, errors.Join(errVerificationImageUnprovable, err)
	}
	api, err := loadDarwinCodeSigning()
	if err != nil {
		return image, errors.Join(errVerificationImageUnprovable, err)
	}
	path := []byte(snapshot.Name())
	url := api.createURL(0, path, len(path), false)
	if url == 0 {
		return image, errVerificationImageUnprovable
	}
	defer api.release(url)
	var clauses []string
	for _, offset := range offsets {
		hash := api.codeHash(url, offset)
		if hash != "" {
			clauses = append(clauses, `cdhash H"`+hash+`"`)
		}
	}
	if len(clauses) == 0 {
		return image, errVerificationImageUnprovable
	}
	image.requirement = strings.Join(clauses, " or ")
	return image, nil
}

func darwinExecutableSlices(snapshot io.ReaderAt) ([]int64, error) {
	fat, err := macho.NewFatFile(snapshot)
	if err == nil {
		var offsets []int64
		for _, arch := range fat.Arches {
			if arch.Type != macho.TypeExec {
				return nil, errVerificationImageUnprovable
			}
			offsets = append(offsets, int64(arch.Offset))
		}
		return offsets, nil
	}
	if !errors.Is(err, macho.ErrNotFat) {
		return nil, err
	}
	thin, err := macho.NewFile(snapshot)
	if err != nil {
		return nil, err
	}
	if thin.Type != macho.TypeExec {
		return nil, errVerificationImageUnprovable
	}
	return []int64{0}, nil
}

func (a darwinCodeSigning) codeHash(url uintptr, offset int64) string {
	var static uintptr
	var status int32
	if offset == 0 {
		status = a.staticCode(url, 0, &static)
	} else {
		const signed64 = 4 // kCFNumberSInt64Type
		number := a.createNumber(0, signed64, &offset)
		if number == 0 {
			return ""
		}
		defer a.release(number)
		key := a.architectureKey
		attributes := a.createDictionary(0, &key, &number, 1, 0, 0)
		if attributes == 0 {
			return ""
		}
		defer a.release(attributes)
		status = a.staticCodeAt(url, 0, attributes, &static)
	}
	if status != 0 || static == 0 {
		return ""
	}
	defer a.release(static)
	const signingInformation = 1 << 1 // kSecCSSigningInformation
	var info uintptr
	if a.signingInfo(static, signingInformation, &info) != 0 || info == 0 {
		return ""
	}
	defer a.release(info)
	hash := a.dictionaryValue(info, a.uniqueHashKey)
	if hash == 0 || a.dataLength(hash) != darwinCodeDirectoryHashSize {
		return ""
	}
	data := a.dataBytes(hash)
	if data == nil {
		return ""
	}
	return hex.EncodeToString(unsafe.Slice(data, darwinCodeDirectoryHashSize))
}

// CodeDirectory hashes use this width even when the signature uses SHA-256.
const darwinCodeDirectoryHashSize = 20

func (image darwinVerificationImage) checkFile(file *os.File) error {
	var current unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &current); err != nil {
		return errors.Join(ErrReviewChanged, err)
	}
	if current.Dev != image.stat.Dev || current.Ino != image.stat.Ino || current.Mode != image.stat.Mode ||
		current.Size != image.stat.Size || current.Mtim != image.stat.Mtim || current.Ctim != image.stat.Ctim {
		return ErrReviewChanged
	}
	return nil
}

func (image darwinVerificationImage) checkProcess(pid int) error {
	api, err := loadDarwinCodeSigning()
	if err != nil {
		return errors.Join(errVerificationImageUnprovable, err)
	}
	if !api.hasExecutableMapping(pid, image.stat) {
		return fmt.Errorf("%w: macOS could not identify the expected executable mapping", errVerificationImageUnprovable)
	}
	const utf8Encoding = 0x08000100 // kCFStringEncodingUTF8
	text := api.createString(0, image.requirement, utf8Encoding)
	if text == 0 {
		return errVerificationImageUnprovable
	}
	defer api.release(text)
	var requirement uintptr
	if api.createRequirement(text, 0, &requirement) != 0 || requirement == 0 {
		return errVerificationImageUnprovable
	}
	defer api.release(requirement)
	const signed64 = 4 // kCFNumberSInt64Type
	childPID := int64(pid)
	number := api.createNumber(0, signed64, &childPID)
	if number == 0 {
		return errVerificationImageUnprovable
	}
	defer api.release(number)
	key := api.pidKey
	attributes := api.createDictionary(0, &key, &number, 1, 0, 0)
	if attributes == 0 {
		return errVerificationImageUnprovable
	}
	defer api.release(attributes)
	var guest uintptr
	if status := api.guest(0, attributes, 0, &guest); status != 0 || guest == 0 {
		return fmt.Errorf("%w: macOS could not identify the loaded code (%d)", errVerificationImageUnprovable, status)
	}
	defer api.release(guest)
	if status := api.checkValidity(guest, 0, requirement); status != 0 {
		return fmt.Errorf("%w: macOS did not validate the loaded code (%d)", errVerificationImageUnprovable, status)
	}
	return nil
}

func (a darwinCodeSigning) hasExecutableMapping(pid int, stat unix.Stat_t) bool {
	// Darwin's public proc_regionwithpathinfo ABI is the same on arm64 and
	// amd64. Compare the mapped vnode's stat fields, which the kernel reads
	// from the mapping itself.
	const (
		regionPathInfo = 8
		vmProtExecute  = 4
		regionAddress  = 80
		regionSize     = 88
		vnodeDevice    = 96
		vnodeInode     = 104
	)
	var region [1272]byte
	var address uint64
	for range 4096 {
		if a.processInfo(int32(pid), regionPathInfo, address, region[:], int32(len(region))) != int32(len(region)) {
			return false
		}
		if binary.NativeEndian.Uint32(region[:])&vmProtExecute != 0 &&
			binary.NativeEndian.Uint32(region[vnodeDevice:]) == uint32(stat.Dev) &&
			binary.NativeEndian.Uint64(region[vnodeInode:]) == stat.Ino {
			return true
		}
		next := binary.NativeEndian.Uint64(region[regionAddress:]) + binary.NativeEndian.Uint64(region[regionSize:])
		if next <= address {
			return false
		}
		address = next
	}
	return false
}
