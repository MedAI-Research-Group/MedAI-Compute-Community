package utils

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	breakpointDir = "./breakpointDir/"
	finishDir     = "./fileDir/"
)

var chunkKey = regexp.MustCompile("^[a-fA-F0-9]{32}$")

func validUploadName(name string) bool {
	return name != "." && filepath.IsLocal(name) && filepath.Base(name) == name &&
		!strings.ContainsAny(name, "/\\:\x00\r\n") && strings.TrimSpace(name) == name
}

// Only the two fixed, application-owned directories may serve as upload roots.
func uploadRoot(dir string) (*os.Root, error) {
	if dir != breakpointDir && dir != finishDir {
		return nil, fs.ErrInvalid
	}
	dir = filepath.Clean(dir)
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, fs.ErrInvalid
	}
	return os.OpenRoot(dir)
}

func openChunks(key string, create bool) (*os.Root, error) {
	if !chunkKey.MatchString(key) {
		return nil, fs.ErrInvalid
	}
	root, err := uploadRoot(breakpointDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if create {
		if err := root.Mkdir(key, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	info, err := root.Lstat(key)
	if err != nil || !info.IsDir() {
		return nil, fs.ErrInvalid
	}
	return root.OpenRoot(key)
}

// BreakPointContinue stores a zero-based chunk. Legacy clients omit the total.
func BreakPointContinue(content []byte, fileName string, contentNumber, contentTotal int, fileMd5 string) (string, error) {
	if !validUploadName(fileName) || contentNumber < 0 || contentTotal < 0 || contentTotal > 0 && contentNumber >= contentTotal {
		return "", fs.ErrInvalid
	}
	chunks, err := openChunks(fileMd5, true)
	if err != nil {
		return "", err
	}
	defer chunks.Close()
	name := fileName + "_" + strconv.Itoa(contentNumber)
	if err = chunks.WriteFile(name, content, 0600); err != nil {
		return "", err
	}
	return breakpointDir + fileMd5 + "/" + name, nil
}

func CheckMd5(content []byte, chunkMd5 string) bool {
	return MD5V(content) == chunkMd5
}

func MakeFile(fileName, fileMd5 string) (string, error) {
	if !validUploadName(fileName) {
		return "", fs.ErrInvalid
	}
	chunks, err := openChunks(fileMd5, false)
	if err != nil {
		return "", err
	}
	defer chunks.Close()
	entries, err := fs.ReadDir(chunks.FS(), ".")
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return "", fs.ErrInvalid
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			return "", fs.ErrInvalid
		}
	}
	output, err := uploadRoot(finishDir)
	if err != nil {
		return "", err
	}
	defer output.Close()
	// Never append to, overwrite, or follow an existing destination.
	fd, err := output.OpenFile(fileName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	complete := false
	defer func() {
		if !complete {
			fd.Close()
			_ = output.Remove(fileName)
		}
	}()
	for i := range entries {
		input, err := chunks.Open(fileName + "_" + strconv.Itoa(i))
		if err != nil {
			return "", err
		}
		_, err = io.Copy(fd, input)
		input.Close()
		if err != nil {
			return "", err
		}
	}
	if err = fd.Close(); err != nil {
		return "", err
	}
	complete = true
	return finishDir + fileName, nil
}

func RemoveChunk(fileMd5 string) error {
	if !chunkKey.MatchString(fileMd5) {
		return fs.ErrInvalid
	}
	root, err := uploadRoot(breakpointDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(fileMd5)
}
