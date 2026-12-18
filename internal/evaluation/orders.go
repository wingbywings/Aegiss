package evaluation

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// CheckOrders compares multisets derived from immutable inputs independently
// of the chosen runner, its grouping algorithm and its receipts.
func CheckOrders(inputs [][]byte, merged, conflicts []byte, column string) string {
	if len(inputs) < 2 {
		return "orders_input_coverage"
	}
	type entry struct {
		row    []string
		source int
	}
	index := map[string][]entry{}
	var header []string
	count := 0
	for i, data := range inputs {
		if !utf8.Valid(data) {
			return "orders_invalid_encoding"
		}
		r := csv.NewReader(bytes.NewReader(data))
		h, err := r.Read()
		if err != nil || len(h) > 256 {
			return "orders_input_header"
		}
		if column == "order_id" {
			for j, name := range h {
				switch name {
				case "订单号", "订单编号":
					h[j] = "order_id"
				case "金额", "订单金额":
					h[j] = "amount"
				}
			}
		}
		if i == 0 {
			header = h
		}
		pos := slices.Index(h, column)
		if pos < 0 || !slices.Equal(header, h) || slices.Contains(h, "_source") {
			return "orders_input_header"
		}
		seen := map[string]bool{}
		for _, v := range h {
			if seen[v] || v == "" {
				return "orders_input_header"
			}
			seen[v] = true
		}
		start := count
		for {
			row, err := r.Read()
			if err == io.EOF {
				break
			}
			count++
			if err != nil || count > 100000 || strings.TrimSpace(row[pos]) == "" {
				return "orders_invalid_record"
			}
			index[row[pos]] = append(index[row[pos]], entry{row, i + 1})
		}
		if count == start {
			return "orders_empty_input"
		}
	}
	encode := func(row []string) string { raw, _ := json.Marshal(row); return string(raw) }
	expected := [2]map[string]int{{}, {}}
	for _, items := range index {
		same := true
		for _, item := range items[1:] {
			same = same && slices.Equal(item.row, items[0].row)
		}
		if same {
			expected[0][encode(items[0].row)]++
			continue
		}
		for _, item := range items {
			expected[1][encode(append(item.row, strconv.Itoa(item.source)))]++
		}
	}
	for i, data := range [][]byte{merged, conflicts} {
		if i == 1 {
			header = append(header, "_source")
		}
		r := csv.NewReader(bytes.NewReader(data))
		h, err := r.Read()
		if err != nil || !slices.Equal(header, h) {
			return "orders_output_header"
		}
		for {
			row, err := r.Read()
			if err == io.EOF {
				break
			}
			key := encode(row)
			if err != nil || expected[i][key] == 0 {
				return "orders_unexpected_row_or_source"
			}
			expected[i][key]--
		}
		for _, remaining := range expected[i] {
			if remaining != 0 {
				return "orders_missing_rows"
			}
		}
	}
	return ""
}
