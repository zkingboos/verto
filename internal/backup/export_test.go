package backup

import (
	"bytes"
	"io"
	"slices"
	"testing"
)

// VolatileColumns exposes the columns ignored by the content hash.
var VolatileColumns = volatileColumns

// ClassifiedTables returns every table this package knows about.
func ClassifiedTables() []string { return slices.Concat(Tables, transientTables, excludedTables) }

// forge rebuilds an archive with valid checksums after edit changed it.
func forge(t *testing.T, data []byte, edit func(m *Manifest, table *TableManifest, body []byte) []byte) []byte {
	t.Helper()
	a, err := OpenArchive(data, "")
	if err != nil {
		t.Fatal(err)
	}
	m := a.Manifest
	w, err := newArchiveWriter(m.SchemaVersion, m.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	i := 0
	err = a.walk(func(_ string, r io.Reader) error {
		if i >= len(m.Tables) {
			return nil
		}
		body, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		tm := m.Tables[i]
		i++
		body = edit(&w.manifest, &tm, body)
		return w.addTable(tm.Name, tm.Columns, tm.Rows, body)
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := w.finish()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// ForgeDuplicateEnvironment repeats the environments rows.
func ForgeDuplicateEnvironment(t *testing.T, data []byte) []byte {
	return forge(t, data, func(_ *Manifest, tm *TableManifest, body []byte) []byte {
		if tm.Name == "environments" {
			tm.Rows *= 2
			body = bytes.Repeat(body, 2)
		}
		return body
	})
}

// ForgeSchemaVersion claims another schema version.
func ForgeSchemaVersion(t *testing.T, data []byte, version int64) []byte {
	return forge(t, data, func(m *Manifest, _ *TableManifest, body []byte) []byte {
		m.SchemaVersion = version
		return body
	})
}

// ForgeTableName renames a table.
func ForgeTableName(t *testing.T, data []byte, from, to string) []byte {
	return forge(t, data, func(_ *Manifest, tm *TableManifest, body []byte) []byte {
		if tm.Name == from {
			tm.Name = to
		}
		return body
	})
}

// ForgeSetting adds a central_settings row.
func ForgeSetting(t *testing.T, data []byte, key, value string) []byte {
	return forge(t, data, func(_ *Manifest, tm *TableManifest, body []byte) []byte {
		if tm.Name == "central_settings" {
			tm.Rows++
			body = append(bytes.Clone(body), (key + "\t" + value + "\t2027-01-01 00:00:00+00\n")...)
		}
		return body
	})
}

// ForgePre0022 builds a valid schema-21 archive from a dump by omitting
// namespace_owners and setting SchemaVersion to 21 without mutating Tables.
func ForgePre0022(t *testing.T, data []byte) []byte {
	t.Helper()
	a, err := OpenArchive(data, "")
	if err != nil {
		t.Fatal(err)
	}
	w, err := newArchiveWriter(21, a.Manifest.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	i := 0
	err = a.walk(func(_ string, r io.Reader) error {
		if i >= len(a.Manifest.Tables) {
			return nil
		}
		body, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		tm := a.Manifest.Tables[i]
		i++
		if tm.Name == "namespace_owners" {
			return nil
		}
		return w.addTable(tm.Name, tm.Columns, tm.Rows, body)
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := w.finish()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// ArchiveText returns the rows of every table in the archive.
func ArchiveText(t *testing.T, data []byte) string {
	var all bytes.Buffer
	forge(t, data, func(_ *Manifest, _ *TableManifest, body []byte) []byte {
		all.Write(body)
		return body
	})
	return all.String()
}
