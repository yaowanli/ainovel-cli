package utils

import (
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// 网络流传的中文小说 txt 大量是 GBK。DecodeText 判错编码就整篇乱码。
func TestDecodeTextGBK(t *testing.T) {
	raw, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("中文小说正文"))
	if err != nil {
		t.Fatal(err)
	}
	if got := DecodeText(raw); got != "中文小说正文" {
		t.Errorf("GBK 解码 = %q", got)
	}
}

// 合法 UTF-8 必须原样通过，不能被二次转码破坏。
func TestDecodeTextUTF8Passthrough(t *testing.T) {
	in := "已经��是 UTF-8 的正文"
	if got := DecodeText([]byte(in)); got != in {
		t.Errorf("UTF-8 透传失败 = %q", got)
	}
}

// BOM 必须剥离，否则首行匹配会带上不可见前缀。
func TestDecodeTextStripsBOM(t *testing.T) {
	got := DecodeText([]byte("\uFEFF第一行"))
	if got != "第一行" {
		t.Errorf("BOM 未剥离 = %q", got)
	}
}

func TestDecodeTextEmpty(t *testing.T) {
	if got := DecodeText(nil); got != "" {
		t.Errorf("空输入 = %q", got)
	}
}

// TruncateRunes 按 rune 截断，不能把一个中文字切成半个（按字节会破坏 UTF-8）。
func TestTruncateRunes(t *testing.T) {
	if got := TruncateRunes("中文测试", 10); got != "中文测试" {
		t.Errorf("未超长应原样返回 = %q", got)
	}
	got := TruncateRunes("中文测试文本", 4)
	if got != "中文测试…" {
		t.Errorf("TruncateRunes = %q", got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Error("截断应补省略号")
	}
	if len([]rune(got)) != 5 {
		t.Errorf("截断后 rune 数 = %d，期望 5", len([]rune(got)))
	}
}

func TestTruncateRunesZeroAndEmoji(t *testing.T) {
	if got := TruncateRunes("abc", 0); got != "…" {
		t.Errorf("n=0 应只返回省略号 = %q", got)
	}
	// emoji 是单 rune 多字节，验证按 rune 而非字节截断。
	if got := TruncateRunes("🙂🙂🙂", 2); got != "🙂🙂…" {
		t.Errorf("emoji 截断 = %q", got)
	}
}

// 粘贴的文本里混进控制字符时必须清掉，但可见文本（含换行归一后的空格）要留。
func TestCleanInputText(t *testing.T) {
	got := CleanInputText("第一行\n第二\t行\x00\x07")
	want := "第一行 第二 行"
	if got != want {
		t.Errorf("CleanInputText = %q, want %q", got, want)
	}
}

func TestCleanInputLine(t *testing.T) {
	if got := CleanInputLine("  hello\tworld\n  "); got != "hello world" {
		t.Errorf("CleanInputLine = %q", got)
	}
}

func TestCleanInputRunes(t *testing.T) {
	// 换行/制表归一为空格，其余控制字符直接丢弃（不占位）。
	got := CleanInputRunes([]rune("a\nb\tc\x00d"))
	if got != "a b cd" {
		t.Errorf("CleanInputRunes = %q", got)
	}
	// 与 CleanInputText 的处理必须一致。
	if got, want := CleanInputRunes([]rune("a\nb\tc\x00d")), CleanInputText("a\nb\tc\x00d"); got != want {
		t.Errorf("CleanInputRunes=%q 与 CleanInputText=%q 不一致", got, want)
	}
}

func TestContainsControl(t *testing.T) {
	if !ContainsControl("abc\x00def") {
		t.Error("含 NUL 应为 true")
	}
	// unicode.IsControl 覆盖 \n / \t / ESC 等，转义序列与裸控制字符都要能识别。
	if !ContainsControl("正常文本\n第二行") {
		t.Error("含换行应判定为含控制字符")
	}
	if ContainsControl("正常文本") {
		t.Error("纯可见文本应为 false")
	}
}
