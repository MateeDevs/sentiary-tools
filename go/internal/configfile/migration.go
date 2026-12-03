package configfile

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/pelletier/go-toml/v2/unstable"
)

// Edit only key tokens so comments, string values, and unrelated keys keep their original bytes.
func migrateIncludeEmpty(data []byte) ([]byte, error) {
	var parser unstable.Parser
	parser.Reset(data)
	var table []string
	var out bytes.Buffer
	cursor := 0
	var visit func(*unstable.Node, []string)
	visit = func(node *unstable.Node, parent []string) {
		path := parent
		var token *unstable.Node
		for keys := node.Key(); keys.Next(); {
			token = keys.Node()
			path = append(path, string(token.Data))
		}
		if len(path) == 3 && (path[0] == "projects" || path[0] == "outputs") && path[2] == "include_empty" {
			raw := token.Raw
			out.Write(data[cursor:raw.Offset])
			quote := data[raw.Offset]
			if quote == '\'' || quote == '"' {
				out.WriteByte(quote)
				out.WriteString("include_missing")
				out.WriteByte(quote)
			} else {
				out.WriteString("include_missing")
			}
			cursor = int(raw.Offset + raw.Length)
		}
		if value := node.Value(); value.Kind == unstable.InlineTable {
			for fields := value.Children(); fields.Next(); {
				visit(fields.Node(), path)
			}
		}
	}
	for parser.NextExpression() {
		node := parser.Expression()
		switch node.Kind {
		case unstable.Table, unstable.ArrayTable:
			table = table[:0]
			for keys := node.Key(); keys.Next(); {
				table = append(table, string(keys.Node().Data))
			}
		case unstable.KeyValue:
			visit(node, table)
		}
	}
	if err := parser.Error(); err != nil || cursor == 0 {
		return nil, err
	}
	out.Write(data[cursor:])
	return out.Bytes(), nil
}

func saveMigration(path string, original, migrated []byte) error {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".sentiary-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(migrated)
	if err == nil {
		err = temp.Chmod(info.Mode().Perm())
	}
	if err = errors.Join(err, temp.Close()); err != nil {
		return err
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if bytes.Equal(current, migrated) {
		return nil
	}
	if !bytes.Equal(current, original) {
		return fmt.Errorf("config changed during migration; retry the pull")
	}
	return os.Rename(temp.Name(), path)
}
