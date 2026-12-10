package main

import (
	"fmt"
	"strings"
)

// dashboardHTML 返回内嵌面板：不依赖任何外部资源，CPA 资源路由直接渲染。
func dashboardHTML() string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">`)
	b.WriteString(`<meta name="viewport" content="width=device-width,initial-scale=1">`)
	b.WriteString(`<title>ModelScope 额度</title><style>`)
	b.WriteString(`
:root{--bg:#f5f7fa;--sf:#fff;--ln:#e2e8f0;--ink:#0f172a;--ink2:#64748b;--brand:#2563eb;--good:#16a34a;--bad:#dc2626;--warn:#d97706}
@media (prefers-color-scheme:dark){:root{--bg:#0b0f14;--sf:#111827;--ln:#1f2937;--ink:#e5e7eb;--ink2:#9ca3af}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--ink);font:14px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",Arial,"PingFang SC","Microsoft YaHei",sans-serif}
.wrap{max-width:1080px;margin:0 auto;padding:20px}
h1{font-size:18px;margin:0 0 4px}
.sub{color:var(--ink2);font-size:12px;margin-bottom:16px}
.cards{display:grid;grid-template-columns:repeat(auto-fit,minmax(180px,1fr));gap:12px;margin-bottom:16px}
.card{background:var(--sf);border:1px solid var(--ln);border-radius:12px;padding:14px}
.card .k{color:var(--ink2);font-size:12px}
.card .v{font-size:22px;font-weight:700;margin-top:4px}
table{width:100%;border-collapse:separate;border-spacing:0 8px}
th{color:var(--ink2);font-size:12px;text-align:left;font-weight:500;padding:0 12px 4px}
td{background:var(--sf);border-top:1px solid var(--ln);border-bottom:1px solid var(--ln);padding:10px 12px;font-size:13px}
tr td:first-child{border-left:1px solid var(--ln);border-radius:12px 0 0 12px}
tr td:last-child{border-right:1px solid var(--ln);border-radius:0 12px 12px 0}
.tag{display:inline-block;padding:1px 8px;border-radius:999px;font-size:11px}
.ok{background:rgba(22,163,74,.12);color:var(--good)}
.bad{background:rgba(220,38,38,.12);color:var(--bad)}
.warn{background:rgba(217,119,6,.12);color:var(--warn)}
.num{font-variant-numeric:tabular-nums}
.foot{color:var(--ink2);font-size:11px;margin-top:14px}
button{background:var(--brand);color:#fff;border:0;border-radius:8px;padding:7px 14px;font-size:13px;cursor:pointer}
button:disabled{opacity:.6}
button.mini{padding:3px 8px;font-size:11px;border-radius:6px;background:transparent;color:var(--brand);border:1px solid var(--brand)}
`)
	b.WriteString(`</style></head><body><div class="wrap">`)
	b.WriteString(`<h1>ModelScope 额度面板</h1>`)
	b.WriteString(`<div class="sub">数据源：账号 JSON 中的 cookie → <code>/openapi/v1/magicubes/*</code>；缓存 60 秒</div>`)
	b.WriteString(`<div class="cards" id="cards"></div>`)
	b.WriteString(`<div style="margin-bottom:10px"><button id="ref">刷新</button><button id="refall" class="mini">全部续期</button></div>`)
	b.WriteString(`<table><thead><tr><th>账号</th><th>站点</th><th>余额</th><th>今日+</th><th>今日-</th><th>模型</th><th>凭证</th><th>状态</th><th></th></tr></thead><tbody id="rows"></tbody></table>`)
	b.WriteString(`<div class="foot" id="foot"></div>`)
	b.WriteString(`</div><script>`)
	b.WriteString(`
const esc = s => String(s == null ? '' : s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
function stateTag(s){
  const m={'active':'ok','cookie-invalid':'bad','no-cookie':'warn','error':'bad','unknown':'warn'};
  return '<span class="tag '+(m[s]||'warn')+'">'+esc(s)+'</span>';
}
async function load(){
  const r = await fetch(location.pathname.replace(/\/$/,'') + '/summary', {cache:'no-store'});
  const j = await r.json();
  const d = (j.result && j.result.data) || j;
  const s = d.summary || d;
  document.getElementById('cards').innerHTML =
    ['账号 '+ (s.count||0), '总余额 '+ (s.totalBalance||0), '今日收益 '+ (s.totalTodayEarned||0), '今日消耗 '+ (s.totalTodaySpent||0)]
      .map(t=>{const i=t.indexOf(' ');return '<div class="card"><div class="k">'+esc(t.slice(0,i))+'</div><div class="v num">'+esc(t.slice(i+1))+'</div></div>'}).join('');
  document.getElementById('rows').innerHTML = (s.accounts||[]).map(a=>
    '<tr><td><div>'+esc(a.username)+'</div><div style="color:var(--ink2);font-size:11px">'+esc(a.email)+'</div></td>'+
    '<td>'+esc(a.site)+'</td><td class="num">'+a.balance+'</td><td class="num">+'+a.todayEarned+'</td>'+
    '<td class="num">-'+a.todaySpent+'</td><td>'+stateTag(a.state)+(a.error?'<div style="color:var(--bad);font-size:11px">'+esc(a.error)+'</div>':'')+'</td></tr>'
  ).join('') || '<tr><td colspan="6" style="text-align:center;color:var(--ink2)">没有账号</td></tr>';
  document.getElementById('foot').textContent = '来源：'+(s.source||'-')+' · 生成于 '+new Date((s.generatedAt||0)*1000).toLocaleString();
}
document.addEventListener('click', async e => {
  const b = e.target.closest && e.target.closest('button.mini');
  if (!b) return;
  b.disabled = true; b.textContent = '…';
  try {
    const r = await fetch(location.pathname.replace(/\/$/,'') + '/refresh?name=' + encodeURIComponent(b.dataset.n), {method:'POST'});
    const j = await r.json();
    b.textContent = j.ok ? 'OK' : '失败';
    if (j.ok) setTimeout(load, 1200);
  } catch (err) { b.textContent = '错误'; }
  b.disabled = false;
});
document.getElementById('refall').onclick = async () => {
  const b = document.getElementById('refall');
  b.disabled = true; b.textContent = '续期中…';
  try {
    const r = await fetch(location.pathname.replace(/\/$/,'') + '/refreshall', {method:'POST'});
    const j = await r.json();
    const ok = (j.results||[]).filter(x=>x.ok).length;
    b.textContent = '成功 ' + ok + '/' + (j.results||[]).length;
    setTimeout(()=>{ b.textContent='全部续期'; load(); }, 1500);
  } catch(e) { b.textContent = '失败'; }
  b.disabled = false;
};
document.getElementById('ref').onclick = async e => { e.target.disabled=true; await load(); e.target.disabled=false; };
load();
`)
	b.WriteString(`</script></body></html>`)
	_ = fmt.Sprintf("%s", "")
	return b.String()
}