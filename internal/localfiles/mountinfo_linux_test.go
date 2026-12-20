//go:build linux

package localfiles

import (
	"strings"
	"testing"
)

func TestTaskMountTable(t *testing.T) {
	base := "/data with\tspace\nand\\slash/7"
	const root = "17 1 8:1 / / rw - ext4 /dev/root rw\n"
	entry := func(p string) string {
		return "24 17 8:1 /file " + p + " rw - ext4 /dev/root rw\n"
	}
	const path = `/data\040with\011space\012and\134slash/7`
	for _, table := range []string{root, root + entry(path+"0"), entry("/data") + root + entry("/data/other")} {
		if err := checkMountTable(strings.NewReader(table), base, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{
		"", "invalid\n", entry("/another"), root + "1 2 8:1 / /broken\n",
		root + entry(path), root + entry(path+"/main"), root + entry(path+"/main/file"),
		root + entry(path+"/i2/space"+`\040`+"here"),
	} {
		if err := checkMountTable(strings.NewReader(table), base, false); err == nil {
			t.Errorf("accepted mount table %q", table)
		}
	}
}
