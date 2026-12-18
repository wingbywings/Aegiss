package material

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func pack(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, part := range parts {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOfficeText(t *testing.T) {
	doc := pack(t, map[string]string{"word/document.xml": `<w:document xmlns:w="urn:word"><w:body><w:p><w:r><w:t>产品</w:t></w:r><w:r><w:t>说明 &amp; 定价</w:t><w:br/><w:t>第二行</w:t></w:r></w:p></w:body></w:document>`})
	text, err := Extract(t.Context(), "报告.DOCX", doc)
	if err != nil || text != "产品说明 & 定价\n第二行\n" {
		t.Fatal(text, err)
	}
	book := pack(t, map[string]string{
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rs1" Target="worksheets/sheet3.xml" Type="x/worksheet" /><Relationship Id="rs2" Target="/xl/worksheets/sheet4.xml" Type="x/worksheet" /></Relationships>`,
		"xl/workbook.xml":            `<workbook><sheets><sheet name="报价" r:id="rs1"/><sheet name="Totals" r:id="rs2"/></sheets></workbook>`,
		"xl/sharedStrings.xml":       `<sst><si><r><t>华</t></r><r><t>东</t></r></si></sst>`,
		"xl/worksheets/sheet3.xml":   `<worksheet><sheetData><row><c r="A1" t="s"><v>0</v></c><c r="C1" t="inlineStr"><is><t>Total</t></is></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet4.xml":   `<worksheet><sheetData><row><c r="B3"><f>SUM(1,2)</f><v>3</v></c></row></sheetData></worksheet>`,
	})
	text, err = Extract(t.Context(), "价格.xlsx", book)
	if err != nil || text != "[Sheet: 报价]\nA1=华东\tC1=Total\n[Sheet: Totals]\nB3=3\n" {
		t.Fatal(text, err)
	}
	for name, raw := range map[string][]byte{"empty.docx": pack(t, map[string]string{"word/document.xml": "<doc/>"}), "corrupt.xlsx": doc, "bad.docx": []byte("broken"), "bad.txt": {0, 1}} {
		if _, err := Extract(t.Context(), name, raw); err == nil {
			t.Fatal(name)
		}
	}
}

func fixturePDF(line string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	stream := "BT /F1 12 Tf 72 720 Td (" + line + ") Tj ET\n"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(stream), stream),
	}
	var offsets strings.Builder
	for i, obj := range objects {
		fmt.Fprintf(&offsets, "%010d 00000 n \n", b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	fmt.Fprintf(&b, "xref\n0 6\n0000000000 65535 f \n%strailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", offsets.String(), b.Len())
	return b.Bytes()
}

func TestPDFText(t *testing.T) {
	text, err := Extract(t.Context(), "test.pdf", fixturePDF("Sample report"))
	if err != nil || text != "[Page 1]\nSample report\n" {
		t.Fatal(text, err)
	}
	if _, err = Extract(t.Context(), "empty.pdf", fixturePDF("")); !errors.Is(err, ErrNoText) {
		t.Fatal(err)
	}
	if _, err = Extract(t.Context(), "broken.pdf", []byte("bad")); !errors.Is(err, ErrDocument) {
		t.Fatal(err)
	}
}

func TestPDFTextContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Extract(ctx, "canceled.pdf", fixturePDF("Sample")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
