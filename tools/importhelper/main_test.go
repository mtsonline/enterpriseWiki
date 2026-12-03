package main

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeExport(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "export.zip")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range map[string]string{
		"exportDescriptor.properties": "exportType=space\nspaceKey=PRIVATE\n",
		"entities.xml": `<hibernate-generic datetime="2026-01-01 00:00:00">` +
			`<object class="Page" package="p"><id name="id">1</id><property name="title"><![CDATA[Private title]]></property><property name="contentStatus"><![CDATA[current]]></property></object>` +
			`<object class="BodyContent" package="c"><id name="id">2</id><property name="body"><![CDATA[<p>Private text</p><ac:structured-macro ac:name="toc"/>]]></property>` +
			`<property name="content" class="Page" package="p"><id name="id">1</id></property><property name="bodyType">2</property></object></hibernate-generic>`,
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

// The whole run: read, report, anonymized copy; existing files are never
// overwritten.
func TestRun(t *testing.T) {
	in := writeExport(t)
	dir := t.TempDir()
	rep, cp := filepath.Join(dir, "report.json"), filepath.Join(dir, "copy.zip")
	if err := run([]string{"-in", in, "-report", rep, "-anonymize", cp, "-lang", "de"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(rep)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"name": "toc"`) || strings.Contains(string(data), "Private") || strings.Contains(string(data), "PRIVATE") {
		t.Fatalf("report: %s", data)
	}
	if st, err := os.Stat(cp); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("copy: %v %v", st, err)
	}
	if err := run([]string{"-in", in, "-report", rep}); err == nil {
		t.Fatal("an existing report was overwritten")
	}
	if err := run([]string{"-in", in, "-anonymize", cp}); err == nil {
		t.Fatal("an existing copy was overwritten")
	}
	if err := run([]string{"-in", cp}); err != nil {
		t.Fatalf("the copy cannot be read again: %v", err)
	}
	if err := run([]string{"-in", in, "-system", "other"}); err == nil {
		t.Fatal("unknown system accepted")
	}
}
