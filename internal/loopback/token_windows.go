// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package loopback

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/localfs"
)

// ensureToken opens the home without following reparse points and uses that
// handle for every token operation. It checks ownership and the protected
// DACL on the token itself. It does not check home ownership or home ACLs,
// which can affect who can remove or replace a directory entry.
func ensureToken(home string) (token, string, error) {
	directory, user, err := openTokenHome(home)
	if err != nil {
		return token{}, "", err
	}
	defer directory.Close()

	path := filepath.Join(home, TokenFileName)
	secret, err := readWindowsToken(directory, path, user)
	if errors.Is(err, fs.ErrNotExist) {
		if err := publishWindowsToken(directory, user); err != nil && !errors.Is(err, fs.ErrExist) {
			return token{}, "", err
		}
		secret, err = readWindowsToken(directory, path, user)
	}
	if err != nil {
		return token{}, "", err
	}
	return secret, path, nil
}

func openTokenHome(home string) (*os.File, *windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, fmt.Errorf("identify current user: %w", err)
	}
	absolute, err := filepath.Abs(home)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve varve home: %w", err)
	}
	directory, err := localfs.OpenSearchDirectory(context.Background(), absolute)
	if err != nil {
		return nil, nil, fmt.Errorf("inspect varve home: %w", err)
	}
	return directory, user.User.Sid, nil
}

func readWindowsToken(home *os.File, path string, user *windows.SID) (token, error) {
	file, err := openRegularWindowsToken(home, path, TokenFileName)
	if err != nil {
		return token{}, err
	}
	defer file.Close()

	if err := localfs.CheckWindowsOwnerOnly(file, user, "token file", true); err != nil {
		return token{}, fmt.Errorf("inspect token file: %w", err)
	}

	return readTokenContent(file, path)
}

func openBearerTokenFile(path string) (*os.File, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve token file: %w", err)
	}
	name := filepath.Base(absolute)
	if !filepath.IsLocal(name) || name == "." {
		return nil, fmt.Errorf("invalid token file name")
	}
	directory, err := localfs.OpenSearchDirectory(context.Background(), filepath.Dir(absolute))
	if err != nil {
		return nil, fmt.Errorf("inspect token directory: %w", err)
	}
	defer directory.Close()

	return openRegularWindowsToken(directory, path, name)
}

func openRegularWindowsToken(home *os.File, path, name string) (*os.File, error) {
	file, err := openWindowsToken(home, name, windows.FILE_GENERIC_READ, windows.FILE_OPEN, nil)
	if err != nil {
		return nil, fmt.Errorf("open token file: %w", err)
	}

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info); err != nil {
		file.Close()
		return nil, fmt.Errorf("inspect token file: %w", err)
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		file.Close()
		return nil, fmt.Errorf("token file %s is not a regular file", path)
	}

	return file, nil
}

// publishWindowsToken writes a private temporary file and publishes it by
// handle without replacing an existing name.
func publishWindowsToken(home *os.File, user *windows.SID) error {
	line, err := generateTokenLine()
	if err != nil {
		return err
	}
	suffix, err := randomTokenFileSuffix()
	if err != nil {
		return err
	}
	file, err := writeOwnerOnlyToken(home, user, "."+TokenFileName+"-"+hex.EncodeToString(suffix), line)
	if err != nil {
		return err
	}
	defer file.Close()

	if err := publishTokenName(home, file); err != nil {
		deleteTokenFile(file)
		return fmt.Errorf("create token file: %w", err)
	}
	return nil
}

// createOwnTokenFile writes line, a listener's own token, to a new file in
// folder, or in the system's temporary folder when folder is empty, with
// the owner-only DACL of the home's token, checked before the token is
// written, and returns its path. The file's name is serve-token- and
// decimal digits, as on Unix.
func createOwnTokenFile(folder, line string) (string, error) {
	if folder == "" {
		folder = os.TempDir()
	}
	absolute, err := filepath.Abs(folder)
	if err != nil {
		return "", fmt.Errorf("resolve token folder: %w", err)
	}
	directory, user, err := openTokenHome(absolute)
	if err != nil {
		return "", err
	}
	defer directory.Close()

	suffix, err := randomTokenFileSuffix()
	if err != nil {
		return "", err
	}
	file, err := writeOwnerOnlyToken(directory, user, TokenFileName+"-"+new(big.Int).SetBytes(suffix).String(), line)
	if err != nil {
		return "", err
	}
	name := filepath.Base(file.Name())
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("close token file: %w", err)
	}

	return filepath.Join(absolute, name), nil
}

// randomTokenFileSuffix returns the random bytes a new token file's name
// ends in, written as digits by its caller.
func randomTokenFileSuffix() ([]byte, error) {
	suffix := make([]byte, 16)
	if _, err := rand.Read(suffix); err != nil {
		return nil, fmt.Errorf("generate token file name: %w", err)
	}

	return suffix, nil
}

// writeOwnerOnlyToken creates in directory a new file called name, which
// must not exist, open to user alone (a protected DACL), checks that the
// descriptor took effect, and only then writes line to it and syncs it.
// The file is returned open; on a failure it is deleted.
func writeOwnerOnlyToken(directory *os.File, user *windows.SID, name, line string) (*os.File, error) {
	sid := user.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")")
	if err != nil {
		return nil, fmt.Errorf("prepare token permissions: %w", err)
	}
	file, err := openWindowsToken(directory, name, windows.FILE_GENERIC_WRITE|windows.DELETE, windows.FILE_CREATE, sd)
	if err != nil {
		return nil, fmt.Errorf("create token file: %w", err)
	}

	// Verify the security descriptor took effect before writing any secret.
	if err := localfs.CheckWindowsOwnerOnly(file, user, "token file", true); err != nil {
		deleteTokenFile(file)
		file.Close()
		return nil, fmt.Errorf("inspect token file: %w", err)
	}
	if _, err := file.WriteString(line); err != nil {
		deleteTokenFile(file)
		file.Close()
		return nil, fmt.Errorf("write token file: %w", err)
	}
	if err := file.Sync(); err != nil {
		deleteTokenFile(file)
		file.Close()
		return nil, fmt.Errorf("sync token file: %w", err)
	}

	return file, nil
}

// deleteTokenFile marks file, opened with DELETE access, to be deleted
// when it is closed.
func deleteTokenFile(file *os.File) {
	deleteFile := byte(1)
	_ = windows.NtSetInformationFile(windows.Handle(file.Fd()), &windows.IO_STATUS_BLOCK{}, &deleteFile, 1, windows.FileDispositionInformation)
}

func publishTokenName(home, file *os.File) error {
	// FILE_RENAME_INFORMATION with ReplaceIfExists left false. The fixed
	// token name is ASCII, so it takes exactly len(TokenFileName) code units.
	info := struct {
		replace    uint32
		root       windows.Handle
		nameLength uint32
		name       [len(TokenFileName)]uint16
	}{root: windows.Handle(home.Fd()), nameLength: uint32(2 * len(TokenFileName))}
	for index := range len(TokenFileName) {
		info.name[index] = uint16(TokenFileName[index])
	}
	err := windows.NtSetInformationFile(windows.Handle(file.Fd()), &windows.IO_STATUS_BLOCK{},
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), windows.FileRenameInformation)
	runtime.KeepAlive(home)
	return tokenWindowsError(err)
}

// openWindowsToken takes a single path component relative to home.
func openWindowsToken(home *os.File, name string, access, disposition uint32, sd *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	component, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	attributes := windows.OBJECT_ATTRIBUTES{
		RootDirectory:      windows.Handle(home.Fd()),
		ObjectName:         component,
		Attributes:         windows.OBJ_CASE_INSENSITIVE,
		SecurityDescriptor: sd,
	}
	attributes.Length = uint32(unsafe.Sizeof(attributes))

	var handle windows.Handle
	err = windows.NtCreateFile(&handle, access|windows.SYNCHRONIZE, &attributes, &windows.IO_STATUS_BLOCK{},
		nil, windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		disposition, windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	runtime.KeepAlive(home)
	if err != nil {
		return nil, tokenWindowsError(err)
	}
	return os.NewFile(uintptr(handle), name), nil
}

func tokenWindowsError(err error) error {
	var status windows.NTStatus
	if errors.As(err, &status) {
		return status.Errno()
	}
	return err
}
