package api

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// An Excel file read as a table, so that nobody has to save it as CSV first.

const (
	sheetMost  = 200 << 20 // of what is packed in the file: a small file can hold a very large one
	sheetCells = 3_000_000
)

type xlCell struct {
	Ref    string  `xml:"r,attr"`
	Type   string  `xml:"t,attr"`
	Style  int     `xml:"s,attr"`
	Value  string  `xml:"v"`
	Inline *xlText `xml:"is"`
}

type xlText struct {
	T string `xml:"t"`
	R []struct {
		T string `xml:"t"`
	} `xml:"r"`
}

func (t *xlText) String() string {
	b := strings.Builder{}
	b.WriteString(t.T)
	for _, x := range t.R {
		b.WriteString(x.T)
	}
	return b.String()
}

var errNoSheet = badField("file", "This is not an Excel file that we can read. Save it as .xlsx or .csv and try again.")

var dateFormat = regexp.MustCompile(`(?i)[ymdhs]`)
var formatPlain = regexp.MustCompile(`"[^"]*"|\[[^\]]*\]|\\.|_.|General`)

// readSheet gives one page of a workbook as CSV, and the names of all pages.
func readSheet(data []byte, want int) (text string, names []string, err error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", nil, errNoSheet
	}
	left := int64(sheetMost)
	open := func(name string) (*xml.Decoder, func(), error) {
		for _, f := range z.File {
			if strings.EqualFold(strings.TrimPrefix(f.Name, "/"), strings.TrimPrefix(name, "/")) {
				r, err := f.Open()
				if err != nil {
					return nil, nil, err
				}
				return xml.NewDecoder(&limited{r, &left}), func() { r.Close() }, nil
			}
		}
		return nil, nil, errNoSheet
	}
	load := func(name string, to any) error {
		d, done, err := open(name)
		if err != nil {
			return err
		}
		defer done()
		return d.Decode(to)
	}
	var book struct {
		Pr struct {
			Mac bool `xml:"date1904,attr"`
		} `xml:"workbookPr"`
		Sheets []struct {
			Name string `xml:"name,attr"`
			ID   string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
		} `xml:"sheets>sheet"`
	}
	var rels struct {
		L []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if load("xl/workbook.xml", &book) != nil || load("xl/_rels/workbook.xml.rels", &rels) != nil || len(book.Sheets) == 0 {
		return "", nil, errNoSheet
	}
	for _, x := range book.Sheets {
		names = append(names, x.Name)
	}
	if want < 0 || want >= len(names) {
		want = 0
	}
	file := ""
	for _, x := range rels.L {
		if x.ID == book.Sheets[want].ID {
			if file = x.Target; !strings.HasPrefix(file, "/") {
				file = path.Join("xl", file)
			}
		}
	}
	// Dates are numbers with a format that shows them as a date.
	var look struct {
		Formats []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		Cells []struct {
			Format int `xml:"numFmtId,attr"`
		} `xml:"cellXfs>xf"`
	}
	load("xl/styles.xml", &look) // a file without looks has no dates
	own := map[int]string{}
	for _, f := range look.Formats {
		own[f.ID] = f.Code
	}
	isDate := make([]bool, len(look.Cells))
	for i, c := range look.Cells {
		code, mine := own[c.Format]
		isDate[i] = c.Format >= 14 && c.Format <= 22 || c.Format >= 45 && c.Format <= 47 || mine && dateFormat.MatchString(formatPlain.ReplaceAllString(code, ""))
	}
	words := []string{}
	if d, done, e := open("xl/sharedStrings.xml"); e == nil {
		defer done()
		for {
			t, e := d.Token()
			if e == io.EOF {
				break
			} else if e != nil {
				return "", nil, tooMuch(e)
			}
			if x, ok := t.(xml.StartElement); ok && x.Name.Local == "si" {
				var v xlText
				if e = d.DecodeElement(&v, &x); e != nil {
					return "", nil, tooMuch(e)
				}
				words = append(words, v.String())
			}
		}
	}
	d, done, err := open(file)
	if err != nil {
		return "", nil, errNoSheet
	}
	defer done()
	b := strings.Builder{}
	w := csv.NewWriter(&b)
	cells, line, width := 0, []string{}, 0
	at := 0
	for {
		t, e := d.Token()
		if e == io.EOF {
			break
		} else if e != nil {
			return "", nil, tooMuch(e)
		}
		switch x := t.(type) {
		case xml.StartElement:
			switch x.Name.Local {
			case "row":
				line, at = line[:0], 0
			case "c":
				var c xlCell
				if e = d.DecodeElement(&c, &x); e != nil {
					return "", nil, tooMuch(e)
				}
				if n := colNumber(c.Ref); n >= 0 {
					at = n
				}
				if at > 999 {
					continue
				}
				for len(line) <= at {
					line = append(line, "")
				}
				v := c.Value
				switch c.Type {
				case "s":
					n, e := strconv.Atoi(v)
					if v = ""; e == nil && n >= 0 && n < len(words) {
						v = words[n]
					}
				case "inlineStr":
					if v = ""; c.Inline != nil {
						v = c.Inline.String()
					}
				case "b":
					v = map[string]string{"1": "yes", "0": "no"}[v]
				case "e":
					v = ""
				case "", "n":
					if f, e := strconv.ParseFloat(v, 64); e == nil {
						if c.Style >= 0 && c.Style < len(isDate) && isDate[c.Style] {
							v = sheetDay(f, book.Pr.Mac)
						} else if strings.ContainsAny(v, "eE") || len(v) > 15 { // 0.1+0.2, and phone numbers in short form
							v = strconv.FormatFloat(math.Round(f*1e9)/1e9, 'f', -1, 64)
						}
					}
				}
				line[at] = strings.TrimSpace(v)
				at++
				if cells++; cells > sheetCells {
					return "", nil, badField("file", "This table is too large. Split it into smaller files.")
				}
			}
		case xml.EndElement:
			if x.Name.Local != "row" || strings.Join(line, "") == "" {
				continue
			}
			for width == 0 && len(line) > 0 && line[len(line)-1] == "" {
				line = line[:len(line)-1]
			}
			if width == 0 {
				width = len(line)
			}
			w.Write(line)
		}
	}
	w.Flush()
	return b.String(), names, nil
}

func tooMuch(err error) error {
	if errors.Is(err, errLarge) {
		return badField("file", "This table is too large. Split it into smaller files.")
	}
	return errNoSheet
}

var errLarge = errors.New("too large")

type limited struct {
	r    io.Reader
	left *int64
}

func (l *limited) Read(p []byte) (int, error) {
	if *l.left <= 0 {
		return 0, errLarge
	}
	n, err := l.r.Read(p)
	*l.left -= int64(n)
	return n, err
}

// colNumber: A is 0, AA is 26. Without a name the cell follows the one before.
func colNumber(ref string) int {
	n := 0
	for i := 0; i < len(ref) && i < 4 && ref[i] >= 'A' && ref[i] <= 'Z'; i++ {
		n = n*26 + int(ref[i]-'A') + 1
	}
	return n - 1
}

// sheetDay turns the number of days since 1900 (or 1904) into words.
func sheetDay(f float64, mac bool) string {
	day := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if mac {
		day = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if f < 0 || f > 2958466 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	t := day.Add(time.Duration(math.Round(f*86400)) * time.Second)
	switch {
	case f < 1:
		return t.Format("15:04")
	case t.Hour()+t.Minute()+t.Second() == 0:
		return t.Format("2006-01-02")
	case t.Second() == 0:
		return t.Format("2006-01-02 15:04")
	}
	return t.Format("2006-01-02 15:04:05")
}

// sheetRead: an Excel file comes in, the table goes back as text. Nothing is kept.
func (s *Server) sheetRead(r *http.Request, id *Ident) (any, error) {
	if !s.limits.ok("sheet:"+itoa(id.User), 60, time.Hour) {
		return nil, &Err{429, "slow_down", "Too many files. Wait a little and try again.", ""}
	}
	r.Body = http.MaxBytesReader(nil, r.Body, 20<<20)
	var from io.Reader = r.Body
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		f, _, err := r.FormFile("file")
		if err != nil {
			return nil, badField("file", "The file is too large. Use at most 20 MB.")
		}
		defer f.Close()
		defer r.MultipartForm.RemoveAll()
		from = f
	}
	data, err := io.ReadAll(from)
	if err != nil {
		return nil, badField("file", "The file is too large. Use at most 20 MB.")
	}
	text, names, err := readSheet(data, int(atoi(r.URL.Query().Get("sheet"))))
	if err != nil {
		return nil, err
	}
	return M{"csv": text, "sheets": names}, nil
}
