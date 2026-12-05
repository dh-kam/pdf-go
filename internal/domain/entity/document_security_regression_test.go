package entity

import "testing"

func TestDocumentCyclicPageTreeDoesNotStackOverflow(t *testing.T) {
	doc := &Document{}

	// Self-referencing /Pages node: /Pages -> /Kids [self]
	cyclicPages := NewDict()
	cyclicPages.Set(Name("Type"), Name("Pages"))
	cyclicPages.Set(Name("Count"), NewInteger(1))
	cyclicPages.Set(Name("Kids"), NewArray(cyclicPages))

	count, err := doc.countLeafPages(cyclicPages)
	if err != nil {
		t.Fatalf("expected graceful termination for cyclic page tree count, got err: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected 0 leaf pages in cyclic tree, got %d", count)
	}

	if _, err := doc.findPageAtIndex(cyclicPages, 0); err == nil {
		t.Fatalf("expected error looking up page in cyclic tree, got nil")
	}
}

func TestDocumentDeepPageTreeRespectsDepthLimitAndValidTreeWorks(t *testing.T) {
	doc := &Document{}

	// 1. Valid 2-level page tree (non-regression)
	leaf1 := NewDict()
	leaf1.Set(Name("Type"), Name("Page"))
	leaf2 := NewDict()
	leaf2.Set(Name("Type"), Name("Page"))

	sub := NewDict()
	sub.Set(Name("Type"), Name("Pages"))
	sub.Set(Name("Count"), NewInteger(2))
	sub.Set(Name("Kids"), NewArray(leaf1, leaf2))

	root := NewDict()
	root.Set(Name("Type"), Name("Pages"))
	root.Set(Name("Count"), NewInteger(2))
	root.Set(Name("Kids"), NewArray(sub))

	count, err := doc.countLeafPages(root)
	if err != nil || count != 2 {
		t.Fatalf("valid tree countLeafPages = (%d, %v), want (2, nil)", count, err)
	}
	got, err := doc.findPageAtIndex(root, 1)
	if err != nil || got != leaf2 {
		t.Fatalf("valid tree findPageAtIndex(1) = (%v, %v), want leaf2", got, err)
	}

	// 2. Excessively deep chain (> maxPageTreeDepth) terminates cleanly without overflow
	cur := NewDict()
	cur.Set(Name("Type"), Name("Page"))
	for i := 0; i < maxPageTreeDepth+20; i++ {
		parent := NewDict()
		parent.Set(Name("Type"), Name("Pages"))
		parent.Set(Name("Count"), NewInteger(1))
		parent.Set(Name("Kids"), NewArray(cur))
		cur = parent
	}
	if _, err := doc.findPageAtIndex(cur, 0); err == nil {
		t.Fatalf("expected depth-limit error for overly deep page tree")
	}
}
