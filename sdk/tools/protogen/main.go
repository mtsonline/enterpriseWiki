// Command protogen writes the Go code of the plugin contract
// (sdk/proto/ewiki/plugin/v1/*.pb.go and *_grpc.pb.go) without protoc:
// the .proto files are compiled in Go (protocompile, as protocheck does),
// and the official generators protoc-gen-go and protoc-gen-go-grpc, pinned
// as tools in sdk/go.mod, get the compiled files as a protoc plugin
// request on their standard input.
//
//	cd sdk && go run ./tools/protogen          # writes the code
//	cd sdk && go run ./tools/protogen -check   # fails if the code is not current (CI)
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"
)

func main() {
	check := flag.Bool("check", false, "fail if the written code differs from what would be written")
	flag.Parse()
	if err := run(*check); err != nil {
		fmt.Fprintln(os.Stderr, "protogen:", err)
		os.Exit(1)
	}
}

func run(check bool) error {
	var files []string
	if err := filepath.WalkDir("proto", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".proto") {
			files = append(files, strings.TrimPrefix(p, "proto/"))
		}
		return err
	}); err != nil {
		return err
	}
	sort.Strings(files)
	comp := protocompile.Compiler{
		Resolver:       protocompile.WithStandardImports(&protocompile.SourceResolver{ImportPaths: []string{"proto"}}),
		SourceInfoMode: protocompile.SourceInfoStandard, // comments go into the code
	}
	compiled, err := comp.Compile(context.Background(), files...)
	if err != nil {
		return fmt.Errorf("compile: %w", err)
	}
	// every file with its imports, imports first (as protoc sends them)
	var all []*descriptorpb.FileDescriptorProto
	seen := map[string]bool{}
	var add func(fd protoreflect.FileDescriptor)
	add = func(fd protoreflect.FileDescriptor) {
		if seen[fd.Path()] {
			return
		}
		seen[fd.Path()] = true
		imps := fd.Imports()
		for i := 0; i < imps.Len(); i++ {
			add(imps.Get(i).FileDescriptor)
		}
		all = append(all, protodesc.ToFileDescriptorProto(fd))
	}
	for _, f := range compiled {
		add(f)
	}
	want := map[string][]byte{}
	for _, gen := range []string{"protoc-gen-go", "protoc-gen-go-grpc"} {
		req := &pluginpb.CodeGeneratorRequest{
			FileToGenerate: files,
			Parameter:      proto.String("paths=source_relative"),
			ProtoFile:      all,
		}
		out, err := generate(gen, req)
		if err != nil {
			return err
		}
		for _, f := range out {
			want[filepath.Join("proto", f.GetName())] = []byte(f.GetContent())
		}
	}
	// generated files that no .proto gives any more are stale
	var stale []string
	_ = filepath.WalkDir("proto", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".pb.go") {
			if _, ok := want[p]; !ok {
				stale = append(stale, p)
			}
		}
		return nil
	})
	var differ []string
	for p, content := range want {
		have, err := os.ReadFile(p) // #nosec G304 -- a file of this module
		if err == nil && bytes.Equal(have, content) {
			continue
		}
		differ = append(differ, p)
		if !check {
			if err := os.WriteFile(p, content, 0o644); err != nil { // #nosec G306 -- source code of the repository
				return err
			}
		}
	}
	if !check {
		for _, p := range stale {
			if err := os.Remove(p); err != nil {
				return err
			}
		}
		fmt.Printf("protogen: %d files current, %d written, %d removed\n", len(want)-len(differ), len(differ), len(stale))
		return nil
	}
	if len(differ)+len(stale) > 0 {
		sort.Strings(differ)
		return fmt.Errorf("the code of the contract is not current (run: cd sdk && go run ./tools/protogen): %s",
			strings.Join(append(differ, stale...), ", "))
	}
	fmt.Printf("protogen: %d files current\n", len(want))
	return nil
}

// generate runs a generator pinned in go.mod (go tool NAME) on req.
func generate(name string, req *pluginpb.CodeGeneratorRequest) ([]*pluginpb.CodeGeneratorResponse_File, error) {
	in, err := proto.Marshal(req)
	if err != nil {
		return nil, err
	}
	var out, errOut bytes.Buffer
	cmd := exec.Command("go", "tool", name) // #nosec G204 -- fixed names of tools pinned in go.mod
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(in), &out, &errOut
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w: %s", name, err, errOut.String())
	}
	var res pluginpb.CodeGeneratorResponse
	if err := proto.Unmarshal(out.Bytes(), &res); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if res.Error != nil {
		return nil, errors.New(name + ": " + res.GetError())
	}
	return res.File, nil
}
