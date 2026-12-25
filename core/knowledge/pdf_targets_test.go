package knowledge

import (
	"context"
	"testing"

	"github.com/xiaomai1011/Aporis/core/memory"
)

func TestPDFOutlineReusesNamedPointsAndSkipsUnreadablePages(t *testing.T) {
	st := openTargetTestStore(t)
	src, err := st.SaveSource(memory.Source{Title: "分类", Subject: "课堂", SourceType: "pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveChunks(src.ID, []memory.Chunk{
		{Seq: 1, Heading: "第 2 页", PageNo: 2, Content: "先量出距离，选择最近的几个邻居。", StartLine: 1, EndLine: 1},
		{Seq: 2, Heading: "第 11 页", PageNo: 11, Content: "错误�编码", StartLine: 1, EndLine: 1},
	}); err != nil {
		t.Fatal(err)
	}
	chunks, err := st.ListChunks(src.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range chunks {
		if _, err := st.SaveKnowledgePoint(memory.KnowledgePoint{SourceID: src.ID, ChunkID: c.ID, Title: []string{"按距离排序", "错误信息"}[i], Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		out, err := NewExtractor(nil).BuildSourceOutline(context.Background(), st, src, chunks, TargetExpandOptions{})
		if err != nil {
			t.Fatal(err)
		}
		named := 0
		for _, v := range out.Targets {
			if v.KPID == "" {
				continue
			}
			if v.Title != "按距离排序" || v.ChunkID != chunks[0].ID {
				t.Fatal(v)
			}
			named++
		}
		if named != 1 {
			t.Fatalf("expected one named target: %+v", out.Targets)
		}
	}
}
