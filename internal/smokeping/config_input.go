package smokeping

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type configLine struct {
	text, file string
	number     int
}

var defineDirective = regexp.MustCompile(`^@define\s+(@[A-Za-z0-9_]+@)\s+(.+)$`)

func expandDefines(lines []configLine) ([]configLine, error) {
	definitions := make(map[string]string)
	var output []configLine
	total := 0
	for _, line := range lines {
		if strings.HasPrefix(line.text, "@define ") || strings.HasPrefix(line.text, "@define\t") {
			parts := defineDirective.FindStringSubmatch(line.text)
			if parts == nil {
				return nil, fmt.Errorf("%s:%d: unsupported @define (use an @NAME@ literal)", line.file, line.number)
			}
			if placeholderValue.MatchString(parts[2]) {
				return nil, fmt.Errorf("%s:%d: nested @define values are not supported", line.file, line.number)
			}
			definitions[parts[1]] = parts[2]
			continue
		}
		for name, value := range definitions {
			count := strings.Count(line.text, name)
			if len(value) > len(name) && count > ((4<<20)-len(line.text))/(len(value)-len(name)) {
				return nil, errors.New("expanded SmokePing configuration exceeds 4 MiB")
			}
			line.text = strings.ReplaceAll(line.text, name, value)
		}
		total += len(line.text) + 1
		if total > 4<<20 {
			return nil, errors.New("expanded SmokePing configuration exceeds 4 MiB")
		}
		output = append(output, line)
	}
	return output, nil
}

func readConfigLines(input io.Reader, file string) ([]configLine, error) {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	var lines []configLine
	number := 0
	for scanner.Scan() {
		number++
		line := strings.TrimSpace(scanner.Text())
		if index := strings.IndexByte(line, '#'); index >= 0 {
			line = strings.TrimSpace(line[:index])
		}
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, `\`) {
			var combined strings.Builder
			for {
				continued := strings.HasSuffix(line, `\`)
				if continued {
					line = strings.TrimSuffix(line, `\`)
				}
				if combined.Len()+len(line) > 4<<20 {
					return nil, errors.New("SmokePing configuration line exceeds 4 MiB")
				}
				combined.WriteString(line)
				if !continued || !scanner.Scan() {
					break
				}
				number++
				combined.WriteByte(' ')
				line = strings.TrimSpace(scanner.Text())
			}
			line = combined.String()
		}
		lines = append(lines, configLine{text: line, file: file, number: number})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}

// ParseFile parses a native configuration and expands relative @include files.
func ParseFile(path string) (Config, error) {
	var total int
	active := make(map[string]bool)
	var load func(string, int) ([]configLine, error)
	load = func(path string, depth int) ([]configLine, error) {
		if depth > 32 {
			return nil, errors.New("SmokePing include depth exceeds 32")
		}
		path, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		identity, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, fmt.Errorf("resolve SmokePing config %q: %w", path, err)
		}
		if active[identity] {
			return nil, fmt.Errorf("SmokePing include cycle at %q", path)
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("open SmokePing config %q: %w", path, err)
		}
		limited := &io.LimitedReader{R: file, N: int64((4 << 20) - total + 1)}
		lines, readErr := readConfigLines(limited, path)
		closeErr := file.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read SmokePing config %q: %w", path, readErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("close SmokePing config %q: %w", path, closeErr)
		}
		if limited.N == 0 {
			return nil, errors.New("expanded SmokePing configuration exceeds 4 MiB")
		}
		total = (4 << 20) + 1 - int(limited.N)
		active[identity] = true
		defer delete(active, identity)
		var result []configLine
		for _, line := range lines {
			if strings.HasPrefix(line.text, "@include ") || strings.HasPrefix(line.text, "@include\t") {
				include := strings.TrimSpace(strings.TrimPrefix(line.text, "@include"))
				if include == "" || strings.HasPrefix(include, "'") || strings.HasPrefix(include, `"`) {
					return nil, fmt.Errorf("%s:%d: invalid or quoted include path", line.file, line.number)
				}
				if !filepath.IsAbs(include) {
					include = filepath.Join(filepath.Dir(path), include)
				}
				included, err := load(include, depth+1)
				if err != nil {
					return nil, fmt.Errorf("%s:%d: %w", line.file, line.number, err)
				}
				result = append(result, included...)
			} else {
				result = append(result, line)
			}
		}
		return result, nil
	}
	lines, err := load(path, 0)
	if err != nil {
		return Config{}, err
	}
	lines, err = expandDefines(lines)
	if err != nil {
		return Config{}, err
	}
	return parseLines(lines)
}
