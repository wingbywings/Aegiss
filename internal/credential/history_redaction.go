package credential

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strings"
)

const historyPrefix = 4
const MaxRedactionVariant = 6 * MaxSize

// RedactionMark is a pair of independently domain-separated keyed hashes.
// It cannot be used to resolve a rotated or revoked connector credential.
type RedactionMark struct {
	Bytes  int
	Prefix [sha256.Size]byte
	Exact  [sha256.Size]byte
}

func (v *Vault) RedactionMarks(project int64, raw []byte) []RedactionMark {
	key := v.redactionKey(project)
	prefix, isMatch := markerHash(key, "prefix"), markerHash(key, "exact")
	variants := redactionVariants(raw)
	slices.Sort(variants)
	marks := make([]RedactionMark, 0, len(variants))
	for _, variant := range slices.Compact(variants) {
		marks = append(marks, RedactionMark{len(variant), prefix(variant[:min(len(variant), historyPrefix)]), isMatch(variant)})
	}
	return marks
}

func (v *Vault) RedactionTag(project int64) [sha256.Size]byte {
	return markerHash(v.redactionKey(project), "tag")("")
}

func (v *Vault) HistoricalRedactor(project int64, marks []RedactionMark) func(string) string {
	if len(marks) == 0 {
		return func(input string) string { return input }
	}
	type digest = [sha256.Size]byte
	var prefixes [historyPrefix + 1]map[digest][]RedactionMark
	for _, mark := range marks {
		n := min(mark.Bytes, historyPrefix)
		if n < 1 || mark.Bytes > MaxRedactionVariant {
			continue
		}
		if prefixes[n] == nil {
			prefixes[n] = make(map[digest][]RedactionMark)
		}
		prefixes[n][mark.Prefix] = append(prefixes[n][mark.Prefix], mark)
	}
	key := v.redactionKey(project)
	return func(input string) string {
		prefix, isMatch := markerHash(key, "prefix"), markerHash(key, "exact")
		cache := make(map[string][]RedactionMark)
		var out strings.Builder
		end := 0
		for i := 0; i < len(input); i++ {
			longest := 0
			for n, bucket := range prefixes {
				if bucket == nil || i+n > len(input) {
					continue
				}
				candidate := input[i : i+n]
				matches, ok := cache[candidate]
				if !ok {
					matches = bucket[prefix(candidate)]
					if len(cache) < 1<<16 {
						cache[candidate] = matches
					}
				}
				for _, mark := range matches {
					if mark.Bytes > longest && i+mark.Bytes <= len(input) &&
						isMatch(input[i:i+mark.Bytes]) == mark.Exact {
						longest = mark.Bytes
					}
				}
			}
			if longest != 0 && i+longest > end {
				if i >= end {
					out.WriteString(input[end:i])
					out.WriteString(redacted)
				}
				end = i + longest
			}
		}
		if end == 0 {
			return input
		}
		out.WriteString(input[end:])
		return out.String()
	}
}

func (v *Vault) redactionKey(project int64) []byte {
	mac := hmac.New(sha256.New, v.requestKey[:])
	_, _ = mac.Write([]byte("aegiss/redaction/v1\x00"))
	var scope [8]byte
	binary.BigEndian.PutUint64(scope[:], uint64(project))
	_, _ = mac.Write(scope[:])
	return mac.Sum(nil)
}

func markerHash(key []byte, domain string) func(string) [sha256.Size]byte {
	mac := hmac.New(sha256.New, key)
	return func(value string) [sha256.Size]byte {
		mac.Reset()
		_, _ = mac.Write([]byte(domain))
		_, _ = mac.Write([]byte(value))
		var digest [sha256.Size]byte
		_ = mac.Sum(digest[:0])
		return digest
	}
}

func DecodeRedactionMark(size int, prefix, exact []byte) (RedactionMark, error) {
	var mark RedactionMark
	if size < 1 || size > MaxRedactionVariant || len(prefix) != sha256.Size || len(exact) != sha256.Size {
		return mark, ErrUnreadable
	}
	mark.Bytes = size
	copy(mark.Prefix[:], prefix)
	copy(mark.Exact[:], exact)
	return mark, nil
}
