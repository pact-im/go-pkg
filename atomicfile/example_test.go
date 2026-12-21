package atomicfile_test

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go.pact.im/x/atomicfile"
)

func ExampleWriteFile() {
	dir, err := os.MkdirTemp("", "atomicfile-example-*")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	target := filepath.Join(dir, "hello.txt")
	if err := atomicfile.WriteFile(target, []byte("hello world"), 0o644); err != nil {
		panic(err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(data))
	// Output:
	// hello world
}

func ExampleCreate() {
	dir, err := os.MkdirTemp("", "atomicfile-example-*")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	target := filepath.Join(dir, "commit.txt")
	f, err := atomicfile.Create(target, 0o644)
	if err != nil {
		panic(err)
	}
	defer func() { _ = f.Abort() }()

	if _, err := f.WriteString("committed"); err != nil {
		panic(err)
	}
	if err := f.Commit(); err != nil {
		panic(err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(data))
	// Output:
	// committed
}

func ExampleOpen() {
	dir, err := os.MkdirTemp("", "atomicfile-example-*")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	target := filepath.Join(dir, "record.txt")
	if err := os.WriteFile(target, []byte("v1:hello"), 0o644); err != nil {
		panic(err)
	}

	f, err := atomicfile.Open(target)
	if err != nil {
		panic(err)
	}
	defer func() { _ = f.Abort() }()

	if _, err := f.WriteAt([]byte("v2"), 0); err != nil {
		panic(err)
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		panic(err)
	}
	if _, err := f.WriteString("!"); err != nil {
		panic(err)
	}
	if err := f.Commit(); err != nil {
		panic(err)
	}

	data, err := os.ReadFile(target)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(data))
	// Output:
	// v2:hello!
}

func ExampleInRoot() {
	dir, err := os.MkdirTemp("", "atomicfile-example-*")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	root, err := os.OpenRoot(dir)
	if err != nil {
		panic(err)
	}
	defer func() { _ = root.Close() }()

	if err := atomicfile.InRoot(root).WriteFile("config.txt", []byte("ok"), 0o644); err != nil {
		panic(err)
	}
	data, err := root.ReadFile("config.txt")
	if err != nil {
		panic(err)
	}
	fmt.Println(string(data))
	// Output:
	// ok
}
