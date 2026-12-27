package utils

import (
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestInstanceHashCompatibility(t *testing.T) {
	long := strings.Repeat("\u754c", 24) + "A1"
	for _, value := range []string{strings.Repeat("\u754c", 23) + "ab1", long, strings.Repeat("\u754c", 63) + "1"} {
		hash, err := HashInstanceSSHPassword(value)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(hash, "$argon2id$") != (len(value) > 72) {
			t.Fatal("unexpected hash format")
		}
		if !CheckInstanceSSHPassword(hash, []byte(value)) || CheckInstanceSSHPassword(hash, []byte(value[:len(value)-1]+"2")) {
			t.Fatal("password comparison failed")
		}
	}
	// Synthetic record created with the previous UTF-8 handling and bcrypt.
	const old = "$2a$04$d//Jzvfhx7AJSlTyKnv5fO4oA.bSykMz3GFS89FzDiYpvdtWTZWHy"
	if CheckInstanceSSHPassword(old, []byte(long)) {
		t.Fatal("retired legacy prehash was accepted")
	}
	prefix := strings.Repeat("\u754c", 23) + "ab1"
	short, err := HashInstanceSSHPassword(prefix)
	if err != nil || CheckInstanceSSHPassword(short, []byte(prefix+"2")) {
		t.Fatal("bcrypt accepted a longer password sharing the same prefix")
	}
	if _, err := HashInstanceSSHPassword(strings.Repeat("\u754c", 64) + "1"); err == nil {
		t.Fatal("accepted more than 64 characters")
	}
}

func TestChunkStorageBoundary(t *testing.T) {
	t.Chdir(t.TempDir())
	key := strings.Repeat("a", 32)
	for _, name := range []string{"", ".", "..", "nested/data", "nested\\data", "other:data", "data\n"} {
		if _, err := BreakPointContinue(nil, name, 0, 1, key); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	if err := RemoveChunk("."); err == nil {
		t.Fatal("accepted non-key directory")
	}
	for _, i := range []int{1, 0} {
		if _, err := BreakPointContinue([]byte{byte('a' + i)}, "data.txt", i, 2, key); err != nil {
			t.Fatal(err)
		}
	}
	dst, err := MakeFile("data.txt", key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := MakeFile("data.txt", key); err == nil {
		t.Fatal("overwrote output")
	}
	if err := RemoveChunk(key); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "ab" {
		t.Fatalf("wrong output %q: %v", got, err)
	}
}

func TestChunkFailureCleanup(t *testing.T) {
	t.Chdir(t.TempDir())
	key := strings.Repeat("b", 32)
	if _, err := BreakPointContinue([]byte("b"), "x", 1, 2, key); err != nil {
		t.Fatal(err)
	}
	if _, err := MakeFile("x", key); err == nil {
		t.Fatal("accepted missing first chunk")
	}
	if _, err := os.Stat("fileDir/x"); !os.IsNotExist(err) {
		t.Fatal("partial file retained")
	}
}

func TestComputeIDBounds(t *testing.T) {
	for _, value := range []int{0, 1, math.MaxInt} {
		if id, err := ParseComputeID(strconv.Itoa(value)); err != nil || id != uint(value) {
			t.Fatalf("incorrect ID %d: %v", id, err)
		}
	}
	for _, value := range []string{"", "-1", "-0", "+1", "1x", " 1", strconv.FormatUint(uint64(math.MaxInt)+1, 10)} {
		if _, err := ParseComputeID(value); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
}
