package types

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/ghodss/yaml"
	yamlv3 "go.yaml.in/yaml/v3"
)

const (
	keyExcluded = "excluded"
	keyKinds    = "kinds"
	// configIndent is the indentation used for keys and items added to a config file.
	configIndent = "  "
)

// errNotEditable is returned if the config file can not be changed line by line.
var errNotEditable = errors.New("not editable by line")

// configFileLock prevents concurrent changes of a config file.
var configFileLock sync.Mutex

// ExcludeKind adds the kind (see GroupResource.GroupKind) to excluded.kinds of the config
// file. The file is changed in place, keeping its comments and formatting.
func ExcludeKind(path, groupKind string) error {
	return updateExcludedKind(path, groupKind, true)
}

// IncludeKind removes the kind (see GroupResource.GroupKind) from excluded.kinds of the config file.
func IncludeKind(path, groupKind string) error {
	return updateExcludedKind(path, groupKind, false)
}

func updateExcludedKind(path, groupKind string, exclude bool) error {
	if path == "" {
		return errors.New("no config file is used")
	}
	if groupKind == "" {
		return errors.New("no kind given")
	}
	configFileLock.Lock()
	defer configFileLock.Unlock()

	// a linked config file is changed, not replaced
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	updated, err := setExcludedKind(content, groupKind, exclude)
	if err != nil {
		return fmt.Errorf("config file %s: %w", path, err)
	}
	if updated == nil {
		// nothing to change
		return nil
	}

	// the changed file is only written if it is read as expected
	check := &Config{}
	if err := yaml.Unmarshal(updated, check); err != nil {
		return fmt.Errorf("config file %s: the change would result in an invalid file: %w", path, err)
	}
	if slices.Contains(check.Excluded.Kinds, groupKind) != exclude {
		return fmt.Errorf("config file %s: excluded.kinds could not be changed", path)
	}

	return writeFileAtomic(path, updated, info.Mode().Perm())
}

// writeFileAtomic replaces the file, so it is never left half written.
func writeFileAtomic(path string, content []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		// the directory is not writable, the file itself may be
		return os.WriteFile(path, content, mode)
	}
	_, err = tmp.Write(content)
	if cErr := tmp.Close(); err == nil {
		err = cErr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), mode)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// setExcludedKind returns the content of the config file with the kind added to or removed
// from excluded.kinds; nil if there is nothing to change.
func setExcludedKind(content []byte, groupKind string, exclude bool) ([]byte, error) {
	var doc yamlv3.Node
	if err := yamlv3.Unmarshal(content, &doc); err != nil {
		return nil, err
	}
	var root *yamlv3.Node
	if len(doc.Content) > 0 {
		root = doc.Content[0]
		if root.Kind != yamlv3.MappingNode {
			return nil, errors.New("is not a mapping")
		}
	}

	_, excluded := mappingValue(root, keyExcluded)
	_, kinds := mappingValue(excluded, keyKinds)
	if kinds != nil && kinds.Kind != yamlv3.SequenceNode && !isNull(kinds) {
		return nil, errors.New("excluded.kinds is not a list")
	}
	present := kinds != nil && slices.ContainsFunc(kinds.Content, func(n *yamlv3.Node) bool { return isKind(n, groupKind) })
	if present == exclude {
		return nil, nil
	}

	updated, err := editLines(content, root, groupKind, exclude)
	if errors.Is(err, errNotEditable) {
		return reEncode(&doc, groupKind, exclude)
	}
	return updated, err
}

// mappingValue returns the key and the value node of a key of a mapping, nil if not found.
func mappingValue(mapping *yamlv3.Node, key string) (keyNode, value *yamlv3.Node) {
	if mapping == nil || mapping.Kind != yamlv3.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i], mapping.Content[i+1]
		}
	}
	return nil, nil
}

func isNull(n *yamlv3.Node) bool {
	return n.Kind == yamlv3.ScalarNode && n.Tag == "!!null"
}

func isKind(n *yamlv3.Node, groupKind string) bool {
	return n.Kind == yamlv3.ScalarNode && n.Value == groupKind
}

func isBlock(n *yamlv3.Node) bool {
	return n.Style&yamlv3.FlowStyle == 0
}

// isEmptyValue reports whether the key has no value at all: nothing follows the key in the file.
func isEmptyValue(n *yamlv3.Node) bool {
	return isNull(n) && n.Value == "" && n.Anchor == ""
}

// scalar is the kind as written into the file, quoted if necessary.
func scalar(groupKind string) (string, error) {
	b, err := yamlv3.Marshal(groupKind)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if strings.Contains(s, "\n") {
		return "", errNotEditable
	}
	return s, nil
}

// editLines changes the file by adding or removing single lines, everything else stays as it is.
func editLines(content []byte, root *yamlv3.Node, groupKind string, exclude bool) ([]byte, error) {
	value, err := scalar(groupKind)
	if err != nil {
		return nil, err
	}
	f := newFileLines(content)

	excludedKey, excluded := mappingValue(root, keyExcluded)
	kindsKey, kinds := mappingValue(excluded, keyKinds)

	switch {
	case !exclude:
		return f.removeItems(kinds, groupKind)

	case root == nil:
		// an empty file
		f.appendLines(keyExcluded+":", configIndent+keyKinds+":", configIndent+configIndent+"- "+value)

	case !isBlock(root) || root.Column != 1:
		return nil, errNotEditable

	case excluded == nil:
		f.appendLines(keyExcluded+":", configIndent+keyKinds+":", configIndent+configIndent+"- "+value)

	case isEmptyValue(excluded):
		indent := strings.Repeat(" ", excludedKey.Column-1) + configIndent
		return f.insertAfterKey(excludedKey, indent+keyKinds+":", indent+configIndent+"- "+value)

	case excluded.Kind != yamlv3.MappingNode || !isBlock(excluded) || len(excluded.Content) == 0:
		return nil, errNotEditable

	case kinds == nil:
		// kinds becomes the first key of excluded
		first := excluded.Content[0]
		if first.Line <= excludedKey.Line {
			return nil, errNotEditable
		}
		indent := strings.Repeat(" ", first.Column-1)
		return f.insertAfterKey(excludedKey, indent+keyKinds+":", indent+configIndent+"- "+value)

	case isEmptyValue(kinds):
		indent := strings.Repeat(" ", kindsKey.Column-1) + configIndent
		return f.insertAfterKey(kindsKey, indent+"- "+value)

	case kinds.Kind != yamlv3.SequenceNode || !isBlock(kinds) || len(kinds.Content) == 0:
		return nil, errNotEditable

	default:
		return f.addItem(kinds, value)
	}
	return f.bytes(), nil
}

// fileLines are the lines of a file, without their line breaks.
type fileLines struct {
	lines []string
	// eol is the line break used in the file.
	eol string
	// finalEOL is true if the last line ends with a line break.
	finalEOL bool
}

func newFileLines(content []byte) *fileLines {
	f := &fileLines{eol: "\n"}
	if bytes.Contains(content, []byte("\r\n")) {
		f.eol = "\r\n"
	}
	text := string(content)
	if text == "" {
		f.finalEOL = true
		return f
	}
	f.finalEOL = strings.HasSuffix(text, f.eol)
	f.lines = strings.Split(strings.TrimSuffix(text, f.eol), f.eol)
	return f
}

func (f *fileLines) bytes() []byte {
	text := strings.Join(f.lines, f.eol)
	if f.finalEOL && len(f.lines) > 0 {
		text += f.eol
	}
	return []byte(text)
}

func (f *fileLines) appendLines(lines ...string) {
	f.lines = append(f.lines, lines...)
	f.finalEOL = true
}

// line returns the line with the given number, starting with 1.
func (f *fileLines) line(number int) (string, bool) {
	if number < 1 || number > len(f.lines) {
		return "", false
	}
	return f.lines[number-1], true
}

// insertAfterKey inserts the lines after the line of a key without a value on its line.
func (f *fileLines) insertAfterKey(key *yamlv3.Node, lines ...string) ([]byte, error) {
	line, ok := f.line(key.Line)
	if !ok || strings.TrimSpace(stripComment(line)) != key.Value+":" {
		return nil, errNotEditable
	}
	f.lines = slices.Insert(f.lines, key.Line, lines...)
	return f.bytes(), nil
}

// stripComment removes a trailing comment of a line with a plain key.
func stripComment(line string) string {
	if before, _, ok := strings.Cut(line, " #"); ok {
		return before
	}
	return line
}

// itemIndent returns the indentation of the line of a list item, if the item is a plain
// single line item.
func (f *fileLines) itemIndent(item *yamlv3.Node) (string, bool) {
	if item.Kind != yamlv3.ScalarNode || item.Style&(yamlv3.LiteralStyle|yamlv3.FoldedStyle) != 0 {
		return "", false
	}
	line, ok := f.line(item.Line)
	if !ok {
		return "", false
	}
	trimmed := strings.TrimLeft(line, " ")
	if !strings.HasPrefix(trimmed, "- ") || !strings.Contains(trimmed, item.Value) {
		return "", false
	}
	return line[:len(line)-len(trimmed)], true
}

// addItem adds an item after the last item of the list.
func (f *fileLines) addItem(list *yamlv3.Node, value string) ([]byte, error) {
	last := list.Content[len(list.Content)-1]
	indent, ok := f.itemIndent(last)
	if !ok {
		return nil, errNotEditable
	}
	f.lines = slices.Insert(f.lines, last.Line, indent+"- "+value)
	if last.Line == len(f.lines)-1 {
		f.finalEOL = true
	}
	return f.bytes(), nil
}

// removeItems removes all items with the given value from the list.
func (f *fileLines) removeItems(list *yamlv3.Node, groupKind string) ([]byte, error) {
	if list == nil || list.Kind != yamlv3.SequenceNode || !isBlock(list) {
		return nil, errNotEditable
	}
	// the last ones first, so the line numbers of the others stay valid
	for _, item := range slices.Backward(list.Content) {
		if !isKind(item, groupKind) {
			continue
		}
		if _, ok := f.itemIndent(item); !ok {
			return nil, errNotEditable
		}
		f.lines = slices.Delete(f.lines, item.Line-1, item.Line)
	}
	return f.bytes(), nil
}

// reEncode changes the parsed file and writes it as a whole: the comments are kept, the
// formatting may change.
func reEncode(doc *yamlv3.Node, groupKind string, exclude bool) ([]byte, error) {
	if len(doc.Content) == 0 {
		return nil, errors.New("is empty")
	}
	root := doc.Content[0]
	excluded := ensureValue(root, keyExcluded, yamlv3.MappingNode, "!!map")
	if excluded == nil {
		return nil, errors.New("excluded is not a mapping")
	}
	kinds := ensureValue(excluded, keyKinds, yamlv3.SequenceNode, "!!seq")
	if kinds == nil {
		return nil, errors.New("excluded.kinds is not a list")
	}
	if exclude {
		kinds.Content = append(kinds.Content, &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!str", Value: groupKind})
	} else {
		kinds.Content = slices.DeleteFunc(kinds.Content, func(n *yamlv3.Node) bool { return isKind(n, groupKind) })
	}

	var buf bytes.Buffer
	enc := yamlv3.NewEncoder(&buf)
	enc.SetIndent(len(configIndent))
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ensureValue returns the value of a key of the mapping having the given kind. A missing
// or empty value is created; nil is returned if the value is of another kind.
func ensureValue(mapping *yamlv3.Node, key string, kind yamlv3.Kind, tag string) *yamlv3.Node {
	_, value := mappingValue(mapping, key)
	switch {
	case value == nil:
		value = &yamlv3.Node{Kind: kind, Tag: tag}
		mapping.Content = append(mapping.Content, &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!str", Value: key}, value)
	case isNull(value):
		// keep the comments of the node
		value.Kind, value.Tag, value.Value, value.Style = kind, tag, "", 0
	case value.Kind != kind:
		return nil
	}
	return value
}
