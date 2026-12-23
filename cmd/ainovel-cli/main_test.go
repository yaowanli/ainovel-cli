package main

import "testing"

func TestParseCLIOptionsVerifyAndExport(t *testing.T) {
	opts, args, err := parseCLIOptions([]string{"--verify", "--dir", "/tmp/book"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Verify || opts.Dir != "/tmp/book" || len(args) != 0 {
		t.Fatalf("unexpected opts: %+v args=%v", opts, args)
	}

	opts, _, err = parseCLIOptions([]string{"--export", "/tmp/out.txt", "--overwrite", "--force", "--from", "1", "--to", "5", "--dir", "/tmp/book"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Export || opts.ExportPath != "/tmp/out.txt" || !opts.Overwrite || !opts.ExportForce || opts.ExportFrom != 1 || opts.ExportTo != 5 || opts.Dir != "/tmp/book" {
		t.Fatalf("unexpected export opts: %+v", opts)
	}

	opts, _, err = parseCLIOptions([]string{"--verify", "--export"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Verify || !opts.Export || opts.ExportPath != "" {
		t.Fatalf("unexpected combined opts: %+v", opts)
	}

	opts, _, err = parseCLIOptions([]string{"--compliance", "--platform", "晋江", "--dir", "/tmp/book"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Compliance || opts.Platform != "晋江" || opts.Dir != "/tmp/book" {
		t.Fatalf("unexpected compliance opts: %+v", opts)
	}
}

func TestParseCLIOptionsRejectsMixedOfflineFlags(t *testing.T) {
	bad := [][]string{
		{"--headless", "--verify"},
		{"--headless", "--export"},
		{"--overwrite"},
		{"--force"},
		{"--verify", "extra"},
		{"--export", "path", "extra"},
		{"--platform", "xx"},
		{"--compliance", "extra"},
	}
	for _, argv := range bad {
		if _, _, err := parseCLIOptions(argv); err == nil {
			t.Fatalf("expected error for %v", argv)
		}
	}
}
