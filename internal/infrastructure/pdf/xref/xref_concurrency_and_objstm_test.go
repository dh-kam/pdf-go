package xref

import (
	"bytes"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/repository"
)

func TestTableFetchConcurrentAndCachesObjectStream(t *testing.T) {
	pdfData := buildCompressedPageTreePDF(t)
	table := NewTable(pdfData)
	require.NoError(t, table.Parse())

	refs := []entity.Ref{
		entity.NewRef(2, 0),
		entity.NewRef(3, 0),
		entity.NewRef(4, 0),
	}

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				ref := refs[(id+i)%len(refs)]
				obj, err := table.Fetch(ref)
				assert.NoError(t, err)
				assert.NotNil(t, obj)
			}
		}(g)
	}
	wg.Wait()

	cached, ok := table.getCachedObjectStream(1)
	require.True(t, ok, "expected ObjStm 1 to be cached after compressed object fetches")
	require.Equal(t, 3, len(cached.offsets))
}

func TestParseObjectStreamRejectsMalformedBoundsWithoutPanic(t *testing.T) {
	cases := []struct {
		name string
		data string
	}{
		{
			name: "negative first",
			data: "1 0 obj\n<< /Type /ObjStm /N 1 /First -5 /Length 8 >>\nstream\n2 0 1234\nendstream\nendobj\n",
		},
		{
			name: "first beyond decoded length",
			data: "1 0 obj\n<< /Type /ObjStm /N 1 /First 999 /Length 8 >>\nstream\n2 0 1234\nendstream\nendobj\n",
		},
		{
			name: "huge N",
			data: "1 0 obj\n<< /Type /ObjStm /N 99999999 /First 4 /Length 8 >>\nstream\n2 0 1234\nendstream\nendobj\n",
		},
		{
			name: "out of bounds object offset",
			data: "1 0 obj\n<< /Type /ObjStm /N 1 /First 7 /Length 10 >>\nstream\n2 9999 123\nendstream\nendobj\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			table := NewTable([]byte(tc.data))
			table.entries = []*repository.XRefEntry{
				nil,
				{Offset: 0, Type: repository.EntryTypeUncompressed},
				{Type: repository.EntryTypeCompressed, ObjectStreamNumber: 1, ObjectStreamIndex: 0},
			}
			_, err := table.Fetch(entity.NewRef(2, 0))
			require.Error(t, err)
		})
	}
}

func TestXRefStreamHandlesCyclicPrevAndHugeIndex(t *testing.T) {
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.7\n")
	xrefOff := pdf.Len()
	// Self-referencing /Prev pointing back to xrefOff, plus valid minimal 1-entry xref stream.
	row := []byte{0, 0, 0, 0, 0, 0, 0}
	fmt.Fprintf(&pdf, "1 0 obj\n<< /Type /XRef /Size 1 /W [1 4 2] /Prev %d /Length %d >>\nstream\n", xrefOff, len(row))
	pdf.Write(row)
	fmt.Fprintf(&pdf, "\nendstream\nendobj\nstartxref\n%d\n%%EOF\n", xrefOff)

	table := NewTable(pdf.Bytes())
	// Must terminate without infinite recursion.
	_ = table.Parse()

	// Huge /Index must be rejected without OOM.
	var bomb bytes.Buffer
	bomb.WriteString("%PDF-1.7\n")
	bombOff := bomb.Len()
	fmt.Fprintf(&bomb, "1 0 obj\n<< /Type /XRef /Size 1 /Index [999999999 1] /W [1 4 2] /Length %d >>\nstream\n", len(row))
	bomb.Write(row)
	fmt.Fprintf(&bomb, "\nendstream\nendobj\nstartxref\n%d\n%%EOF\n", bombOff)

	bombTable := NewTable(bomb.Bytes())
	err := bombTable.parseXRefStreamWithDetails(uint64(bombOff))
	require.Error(t, err)
}
