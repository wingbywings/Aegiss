package material

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"path"
	"strconv"
	"strings"
)

type office struct {
	ctx       context.Context
	files     map[string]*zip.File
	remaining uint64
}

// Stream only the parts we need, with an aggregate decompression budget.
func (o *office) walk(name string, visit func(xml.Token) error) error {
	f := o.files[name]
	if f == nil {
		return ErrDocument
	}
	if f.UncompressedSize64 > o.remaining {
		return ErrLimit
	}
	o.remaining -= f.UncompressedSize64
	r, err := f.Open()
	if err != nil {
		return ErrDocument
	}
	defer r.Close()
	dec := xml.NewDecoder(r)
	depth := 0
	for {
		if o.ctx.Err() != nil {
			return o.ctx.Err()
		}
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return ErrDocument
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
			if depth > 128 {
				return ErrLimit
			}
		case xml.EndElement:
			depth--
		}
		if err := visit(tok); err != nil {
			return err
		}
	}
}

func officeText(ctx context.Context, raw []byte, ext string) (string, error) {
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", ErrDocument
	}
	if len(z.File) > 10000 {
		return "", ErrLimit
	}
	o := office{ctx: ctx, files: make(map[string]*zip.File), remaining: 96 << 20}
	for _, f := range z.File {
		o.files[f.Name] = f
	}
	var out output
	if ext == ".xlsx" {
		err = o.workbook(&out)
	} else {
		inText := false
		err = o.walk("word/document.xml", func(tok xml.Token) error {
			switch v := tok.(type) {
			case xml.StartElement:
				switch v.Name.Local {
				case "t":
					inText = true
				case "tab":
					return out.add("\t")
				case "br", "cr":
					return out.add("\n")
				}
			case xml.CharData:
				if inText {
					return out.add(string(v))
				}
			case xml.EndElement:
				switch v.Name.Local {
				case "t":
					inText = false
				case "p", "tr":
					return out.add("\n")
				case "tc":
					return out.add("\t")
				}
			}
			return nil
		})
	}
	return out.String(), err
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (o *office) workbook(out *output) error {
	targets := map[string]string{}
	err := o.walk("xl/_rels/workbook.xml.rels", func(t xml.Token) error {
		if e, ok := t.(xml.StartElement); ok && e.Name.Local == "Relationship" && strings.HasSuffix(attr(e, "Type"), "/worksheet") && attr(e, "TargetMode") != "External" {
			file := attr(e, "Target")
			if strings.HasPrefix(file, "/") {
				file = strings.TrimPrefix(file, "/")
			} else {
				file = path.Join("xl", file)
			}
			if len(targets) >= 2000 {
				return ErrLimit
			}
			targets[attr(e, "Id")] = file
		}
		return nil
	})
	if err != nil {
		return err
	}
	type sheet struct{ name, file string }
	var sheets []sheet
	err = o.walk("xl/workbook.xml", func(t xml.Token) error {
		if e, ok := t.(xml.StartElement); ok && e.Name.Local == "sheet" {
			if len(sheets) >= 2000 {
				return ErrLimit
			}
			if file := targets[attr(e, "id")]; file != "" {
				sheets = append(sheets, sheet{attr(e, "name"), file})
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	var shared []string
	if o.files["xl/sharedStrings.xml"] != nil {
		var str output
		capture := false
		err = o.walk("xl/sharedStrings.xml", func(t xml.Token) error {
			switch v := t.(type) {
			case xml.StartElement:
				capture = v.Name.Local == "t"
			case xml.CharData:
				if capture {
					return str.add(string(v))
				}
			case xml.EndElement:
				capture = false
				if v.Name.Local == "si" {
					if len(shared) >= 1_000_000 {
						return ErrLimit
					}
					shared = append(shared, str.String())
					str.Reset()
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	for _, s := range sheets {
		if err = o.sheet(s.file, s.name, shared, out); err != nil {
			return err
		}
	}
	return nil
}

func (o *office) sheet(file, name string, shared []string, out *output) error {
	var kind, ref string
	var value, formula output
	capture := ""
	started, row := false, false
	return o.walk(file, func(t xml.Token) error {
		switch v := t.(type) {
		case xml.StartElement:
			switch v.Name.Local {
			case "c":
				kind, ref = attr(v, "t"), attr(v, "r")
				value.Reset()
				formula.Reset()
			case "t", "v", "f":
				capture = v.Name.Local
			}
		case xml.CharData:
			switch capture {
			case "t", "v":
				return value.add(string(v))
			case "f":
				return formula.add(string(v))
			}
		case xml.EndElement:
			capture = ""
			switch v.Name.Local {
			case "row":
				if row {
					row = false
					return out.add("\n")
				}
			case "c":
				s := value.String()
				if kind == "s" && s != "" {
					idx, err := strconv.Atoi(strings.TrimSpace(s))
					if err != nil || idx < 0 || idx >= len(shared) {
						return ErrDocument
					}
					s = shared[idx]
				} else if kind == "b" {
					if s == "1" {
						s = "TRUE"
					} else {
						s = "FALSE"
					}
				}
				if s == "" && formula.Len() > 0 {
					s = "=" + formula.String()
				}
				if s == "" {
					return nil
				}
				if !started {
					started = true
					if out.add("[Sheet: "+name+"]\n") != nil {
						return ErrLimit
					}
				}
				if row && out.add("\t") != nil {
					return ErrLimit
				}
				row = true
				if ref != "" && out.add(ref+"=") != nil {
					return ErrLimit
				}
				return out.add(s)
			}
		}
		return nil
	})
}
