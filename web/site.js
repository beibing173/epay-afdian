'use strict';
document.documentElement.classList.add("js");
const $ = (selector, parent = document) => parent.querySelector(selector);
const all = (selector, parent = document) => Array.from(parent.querySelectorAll(selector));

function setupMenu() {
  const menu = $('#menu');
  if (!menu) return;
  const shade = $('#shade');
  const trigger = $('.dock [data-menu]');
  const small = matchMedia('(max-width:900px)');
  for (const link of all('.nav a, .dock a')) {
    if (link.pathname === location.pathname) link.setAttribute('aria-current', 'page');
  }
  if (!$('.dock [aria-current]')) trigger.classList.add('selected');
  function toggle(open) {
    document.body.classList.toggle('menu-open', open);
    trigger.setAttribute('aria-expanded', String(open));
    shade.hidden = !open;
    for (const node of all('.content,.topbar,.dock')) node.inert = open;
    if (open) {
      $('#feedback').textContent = '';
      menu.setAttribute('role','dialog');
      menu.setAttribute('aria-modal','true');
      menu.setAttribute('aria-label',$('.menu-head').textContent.trim());
      $('[data-menu]',menu).focus();
    } else {
      menu.removeAttribute('role');
      menu.removeAttribute('aria-modal');
      if (small.matches) trigger.focus();
    }
  }
  trigger.onclick = () => toggle(true);
  shade.onclick = $('[data-menu]',menu).onclick = () => toggle(false);
  document.addEventListener('keydown', e => {
    if (e.key === 'Escape' && !shade.hidden) toggle(false);
  });
  small.addEventListener('change', () => {if (!shade.hidden) toggle(false)});
}
setupMenu();

let feedbackTimer;
function message(text) {
  const output = $('#feedback');
  output.textContent = text;
  clearTimeout(feedbackTimer);
  feedbackTimer = setTimeout(() => output.textContent = '', 2400);
}
document.addEventListener('click', async e => {
  const button = e.target.closest('[data-copy]');
  if (!button) return;
  const source = $('code',button.parentElement);
  try {
    await navigator.clipboard.writeText(source.textContent);
    message('已复制');
  } catch {
    const range = document.createRange();
    range.selectNodeContents(source);
    const selection = getSelection();
    selection.removeAllRanges();
    selection.addRange(range);
    let copied = false;
    try {copied = document.execCommand('copy')} catch {}
    message(copied ? '已复制' : '已选中文本，请手动复制');
  }
});

function prepareTable(wrapper) {
  const rows = all('tbody tr:not(.empty)',wrapper);
  if (wrapper.classList.contains('wide')) {
    if (rows.length) {
      wrapper.classList.add('summaries');
      const headers = $('thead tr',wrapper);
      const cells = all('td',rows[0]);
      const count = cells.filter(c => c.classList.contains('key')).length;
      wrapper.style.setProperty('--columns',count);
      all('th',headers).forEach((el,i) => el.hidden = !cells[i].classList.contains('key'));
      const extra = document.createElement('th');
      extra.textContent='详情';
      headers.append(extra);
    }
    for (const row of rows) {
      row.classList.add('foldable');
      const cell = row.insertCell();
      cell.className = 'expand-cell';
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'expand';
      btn.textContent = '展开';
      btn.setAttribute('aria-expanded','false');
      btn.onclick = () => {
        const open = row.classList.toggle('open');
        btn.textContent = open ? '收起' : '展开';
        btn.setAttribute('aria-expanded',String(open));
      };
      cell.append(btn);
    }
  }
  const size = 15;
  if (rows.length <= size) return;
  const pager = document.createElement('div');
  pager.className = 'pager';
  pager.innerHTML = '<button type="button">上一页</button><span aria-live="polite"></span><button type="button">下一页</button>';
  const [prev,next] = all('button',pager);
  wrapper.after(pager);
  function show(start, move) {
    rows.forEach((row,i) => row.hidden = i < start || i >= start + size);
    $('span',pager).textContent = (start+1)+'–'+Math.min(start+size,rows.length)+' / '+rows.length;
    prev.disabled = start === 0;
    next.disabled = start + size >= rows.length;
    prev.onclick = () => show(start-size,true);
    next.onclick = () => show(start+size,true);
    if (move) {
      wrapper.tabIndex = -1;
      wrapper.focus({preventScroll:true});
      wrapper.scrollIntoView({block:'start'});
    }
  }
  show(0,false);
}
all('.records').forEach(prepareTable);
