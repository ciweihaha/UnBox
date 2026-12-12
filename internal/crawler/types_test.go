package crawler

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestDetailPromotesVodContent(t *testing.T) {
	detail := Detail{Vod: Vod{VodContent: "简介"}}
	if detail.VodContent != "简介" {
		t.Fatalf("Detail.VodContent = %q, want %q", detail.VodContent, "简介")
	}
}

// TestFilterMapRejectsOversizedGzip：filter 来自远程规则脚本，
// gzip 解压必须有上限，防压缩炸弹把内存撑爆。
func TestFilterMapRejectsOversizedGzip(t *testing.T) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(bytes.Repeat([]byte(" "), (4<<20)+1)); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(base64.StdEncoding.EncodeToString(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	var m FilterMap
	err = m.UnmarshalJSON(encoded)
	if err == nil || !strings.Contains(err.Error(), "超过") {
		t.Fatalf("超限 filter 应报大小错误，got %v", err)
	}
}
