package main

import (
	"slices"
	"strings"
)

// removeTags takes tags out of the tags property in the front matter of
// content, which it reads and refuses as captureTags does. Tags are compared
// once both sides are normalized. When no tag is left the property goes, and
// so does the front matter when nothing else is in it, with the blank line
// that set it apart. Comments are kept, and the rest of the text stays as it is.
func removeTags(content string, tags []string) (string, error) {
	remove, err := normalizeTags(tags)
	if err != nil || len(remove) == 0 {
		return content, err
	}
	end := frontMatterEnd(content)
	if end == 0 {
		return content, nil
	}
	p, err := findTagsProperty(content, end)
	if err != nil || !p.found {
		return content, err
	}
	had, err := normalizeTags(p.tags)
	if err != nil {
		return content, err
	}
	kept := slices.DeleteFunc(slices.Clone(had), func(tag string) bool { return slices.Contains(remove, tag) })
	if len(kept) == len(had) {
		return content, nil
	}
	var result string
	if len(kept) > 0 {
		result = content[:p.from] + p.line(kept) + content[p.to:]
	} else {
		comments := p.after
		if p.comment != "" {
			comments = p.indent + p.comment + "\n" + comments
		}
		result = content[:p.from] + comments + content[p.to:]
		if end := frontMatterEnd(result); end > 0 {
			lines := capturePropertyLines(result, end)
			if strings.TrimSpace(strings.Join(lines[1:len(lines)-1], "")) == "" {
				result = result[end:]
				if strings.HasPrefix(result, "\r\n") {
					result = result[2:]
				} else {
					result = strings.TrimPrefix(result, "\n")
				}
			}
		}
	}
	if !captureKeepsProperties(p.values, result, kept) {
		return content, messageError("bCaptureTagsMetadata", nil)
	}
	return result, nil
}
