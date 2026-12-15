package arithaudit

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func ScanTree(root string, dirs []string) ([]Finding, error) {
	s, err := loadTree(root, dirs)
	if err != nil {
		return nil, err
	}
	return s.findings, nil
}

func ReadAllowlist(path string) (map[string]Classification, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	allowed := make(map[string]Classification)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 || strings.TrimSpace(parts[2]) == "" {
			return nil, fmt.Errorf("invalid arithmetic allowlist line %q", line)
		}
		count, err := strconv.Atoi(parts[1])
		if err != nil || count <= 0 {
			return nil, fmt.Errorf("invalid arithmetic allowlist count %q", parts[1])
		}
		if _, duplicate := allowed[parts[0]]; duplicate {
			return nil, fmt.Errorf("duplicate arithmetic allowlist key %q", parts[0])
		}
		allowed[parts[0]] = Classification{Count: count, Reason: parts[2]}
	}
	return allowed, scanner.Err()
}
