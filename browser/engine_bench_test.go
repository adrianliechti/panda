package browser

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Page-load benchmarks used to compare JavaScript engines.
//
//	go test ./browser -run '^$' -bench 'PageLoad' -benchtime 20x

const benchBlankPage = `<!DOCTYPE html><html><head><title>t</title></head><body></body></html>`

var benchDOMPage = func() string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html><head><title>bench</title><style>.a{color:red}</style></head><body><ul id=list>`)
	for i := 0; i < 300; i++ {
		b.WriteString(`<li class="item a"><a href="/x">link</a> <span>text</span></li>`)
	}
	b.WriteString(`</ul><script>
var n = 0;
for (var i = 0; i < 2000; i++) {
  var d = document.createElement('div');
  d.className = 'c' + (i % 7);
  d.setAttribute('data-i', i);
  d.textContent = 'item ' + i;
  document.body.appendChild(d);
}
document.querySelectorAll('li.item').forEach(function (li) { n += li.textContent.length; });
var c3 = document.getElementsByClassName('c3').length;
var json = JSON.stringify([...document.querySelectorAll('div')].slice(0, 200).map(d => ({t: d.textContent, i: d.dataset.i})));
window.result = n + ':' + c3 + ':' + json.length;
</script></body></html>`)
	return b.String()
}()

func benchLoad(b *testing.B, page string) {
	br := New(Options{})
	defer br.Close()
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := br.NewPage()
		if err := p.SetContent(ctx, page); err != nil {
			b.Fatal(err)
		}
		p.Close()
	}
}

func BenchmarkPageLoadBlank(b *testing.B) { benchLoad(b, benchBlankPage) }
func BenchmarkPageLoadDOM(b *testing.B)   { benchLoad(b, benchDOMPage) }

// TestEngineFirstLoad reports the cold (first page in the process) load time.
func TestEngineFirstLoad(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	br := New(Options{})
	defer br.Close()
	start := time.Now()
	p := br.NewPage()
	if err := p.SetContent(context.Background(), benchBlankPage); err != nil {
		t.Fatal(err)
	}
	t.Logf("first blank page load: %v", time.Since(start))
	p.Close()
}
