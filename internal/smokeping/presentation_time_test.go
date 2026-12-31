package smokeping

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPresentationTimeAgainstPerl(t *testing.T) {
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	stamp := time.Date(2021, 1, 1, 23, 59, 58, 0, time.UTC)
	format := "Graph %F %H:%M:%S week %G-W%V-%u %%"
	got, err := FormatPresentationTime(format, stamp)
	if err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(perl, "-MPOSIX=strftime", "-e", `print strftime($ARGV[0], gmtime($ARGV[1]))`, format, strconv.FormatInt(stamp.Unix(), 10)).CombinedOutput()
	if err != nil || got != string(output) {
		t.Fatalf("caption differs from Perl: %q, %q, %v", got, output, err)
	}
	local := stamp.In(time.FixedZone("fixture", -5*60*60))
	got, err = FormatPresentationTime(format, local)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(perl, "-MPOSIX=strftime", "-e", `print strftime($ARGV[0], localtime($ARGV[1]))`, format, strconv.FormatInt(stamp.Unix(), 10))
	cmd.Env = append(os.Environ(), "TZ=UTC+05", "LC_ALL=C")
	output, err = cmd.CombinedOutput()
	if err != nil || got != string(output) {
		t.Fatalf("local caption differs from Perl: %q, %q, %v", got, output, err)
	}
	for _, invalid := range []string{"", "%", "%n", "%z", "line\nbreak", string([]byte{0xff}), strings.Repeat("%F", 125)} {
		if _, err := FormatPresentationTime(invalid, stamp); err == nil {
			t.Errorf("accepted invalid caption format %q", invalid)
		}
	}
}
