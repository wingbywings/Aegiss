package taskplan

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/wingbywings/Aegiss/internal/research"
)

// Execute operates on supplied bytes only. It has no filesystem or network
// access, and does not evaluate text as code.
func Execute(ctx context.Context, step Step, inputs [][]byte) ([][]byte, error) {
	if !validOperation(step) || len(inputs) != len(step.Inputs) {
		return nil, errors.New("invalid file operation")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	total := 0
	for _, input := range inputs {
		if len(input) > MaxBytes-total {
			return nil, errors.New("step input limit exceeded")
		}
		total += len(input)
	}
	switch step.Operation {
	case "write_text":
		return [][]byte{[]byte(step.Text)}, nil
	case "copy":
		return [][]byte{inputs[0]}, nil
	case "concat":
		return [][]byte{bytes.Join(inputs, nil)}, nil
	case "normalize_orders":
		r := csv.NewReader(bytes.NewReader(inputs[0]))
		h, err := r.Read()
		if err != nil || len(h) > 256 {
			return nil, errors.New("invalid order header")
		}
		var out bytes.Buffer
		w := csv.NewWriter(&out)
		aliases := map[string]string{"订单号": "order_id", "订单编号": "order_id", "金额": "amount", "订单金额": "amount"}
		for i, name := range h {
			if alias := aliases[name]; alias != "" {
				h[i] = alias
			}
		}
		_ = w.Write(h)
		for n := 0; ; n++ {
			row, err := r.Read()
			if err == io.EOF {
				break
			}
			if err != nil || n >= 100000 || ctx.Err() != nil {
				return nil, errors.New("invalid order data")
			}
			_ = w.Write(row)
		}
		w.Flush()
		if out.Len() > MaxBytes {
			return nil, errors.New("normalized output too large")
		}
		return [][]byte{out.Bytes()}, nil
	case "merge_csv":
		return mergeCSV(ctx, step.Column, inputs)
	case "market_report":
		report, err := research.Forecast(ctx, inputs[0])
		if err != nil {
			return nil, err
		}
		raw, err := research.ReportBytes(report)
		return [][]byte{raw}, err
	case "market_settlement":
		report, err := research.ReplaySettlement(ctx, inputs[0], inputs[1])
		if err != nil {
			return nil, err
		}
		raw, err := research.ReportBytes(report)
		return [][]byte{raw}, err
	}
	return nil, errors.New("unknown file operation")
}

type csvRow struct {
	fields []string
	source int
}
type csvGroup struct {
	rows     []csvRow
	conflict bool
}

func mergeCSV(ctx context.Context, column string, inputs [][]byte) ([][]byte, error) {
	var header []string
	var keys []string
	index := -1
	groups := make(map[string]*csvGroup)
	totalRows := 0
	for source, input := range inputs {
		reader := csv.NewReader(bytes.NewReader(input))
		current, err := reader.Read()
		if err != nil {
			return nil, fmt.Errorf("input %d has no readable CSV header: %w", source+1, err)
		}
		if len(current) > 256 {
			return nil, errors.New("CSV column limit exceeded")
		}
		if header == nil {
			header = current
			index = slices.Index(header, column)
			if index < 0 || slices.Contains(header[index+1:], column) || slices.Contains(header, "_source") {
				return nil, errors.New("invalid or ambiguous CSV key column")
			}
		} else if !slices.Equal(header, current) {
			return nil, fmt.Errorf("input %d has a different CSV header", source+1)
		}
		rows := 0
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			fields, err := reader.Read()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil || strings.TrimSpace(fields[index]) == "" {
				return nil, fmt.Errorf("invalid record %d in input %d", rows+1, source+1)
			}
			rows++
			totalRows++
			if totalRows > 100_000 {
				return nil, errors.New("CSV record limit exceeded")
			}
			key := fields[index]
			row := csvRow{fields, source + 1}
			group, exists := groups[key]
			if !exists {
				keys = append(keys, key)
				groups[key] = &csvGroup{rows: []csvRow{row}}
			} else {
				group.conflict = group.conflict || !slices.Equal(fields, group.rows[0].fields)
				group.rows = append(group.rows, row)
			}
		}
		if rows == 0 {
			return nil, fmt.Errorf("input %d has no CSV records", source+1)
		}
	}

	var merged, conflicts bytes.Buffer
	result, details := csv.NewWriter(&merged), csv.NewWriter(&conflicts)
	_ = result.Write(header)
	_ = details.Write(append(slices.Clone(header), "_source"))
	for _, key := range keys {
		group := groups[key]
		if !group.conflict {
			_ = result.Write(group.rows[0].fields)
			continue
		}
		for _, row := range group.rows {
			_ = details.Write(append(slices.Clone(row.fields), strconv.Itoa(row.source)))
		}
	}
	result.Flush()
	details.Flush()
	if merged.Len()+conflicts.Len() > MaxBytes {
		return nil, errors.New("step output limit exceeded")
	}
	return [][]byte{merged.Bytes(), conflicts.Bytes()}, nil
}
