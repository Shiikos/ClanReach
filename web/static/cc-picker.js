// 选国家区号的小列表：联系人表单和打电话窗口共用。
// 用法：<div class="cc-num"><button class="cc-btn" data-code="1">…</button><input type="hidden">…</div>
// 选好后按钮上冒出 cc-change 事件，detail 是选中的国家。
window.CC = (function () {
    var loading = null, all = [], pop = null, find, list, btn = null, shown = [], at = -1;

    function load() {
        if (!loading) {
            loading = fetch('/api/phone/config').then(function (r) {
                if (!r.ok) throw new Error('国家列表没载入，刷新页面再试');
                return r.json();
            }).then(function (d) { all = d.countries || []; return all; });
            loading.catch(function () { loading = null; });
        }
        return loading;
    }

    function byCode(code) { return all.filter(function (c) { return c.code === code; })[0] || null; }

    // 国际写法（+52 55…、0052 55…）拆成国家和本地号码；认不出返回 null
    function split(text) {
        var t = String(text).trim();
        if (!/^(\+|00)/.test(t)) return null;
        var d = t.replace(/\D/g, '').replace(t[0] === '+' ? /^$/ : /^00/, ''), best = null;
        all.forEach(function (c) { if (d.indexOf(c.code) === 0 && d.length > c.code.length + 5 && (!best || c.code.length > best.code.length)) best = c; });
        return best && { country: best, local: d.slice(best.code.length) };
    }

    function set(b, code, name) {
        b.dataset.code = code || '';
        b.dataset.name = name || '';
        b.classList.toggle('is-empty', !code);
        b.textContent = code ? name + ' ' : '选国家 ';
        if (code) { var i = document.createElement('i'); i.textContent = '+' + code; b.appendChild(i); }
        b.setAttribute('aria-label', code ? '国家区号：' + name + ' +' + code + '，点一下更换' : '选国家区号');
        var h = b.parentNode.querySelector('input[type=hidden]');
        if (h) h.value = code || '';
    }

    function build() {
        pop = document.createElement('div');
        pop.className = 'cc-pop';
        pop.hidden = true;
        pop.innerHTML = '<div class="search-box"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="11" cy="11" r="7"></circle><path d="m20 20-3.5-3.5"></path></svg>' +
            '<input class="input" type="text" role="combobox" aria-expanded="true" aria-controls="cc-list" aria-label="搜国家或区号" placeholder="搜国家或区号" autocomplete="off"></div>' +
            '<div class="cc-list" id="cc-list" role="listbox" aria-label="国家和地区"></div>';
        document.body.appendChild(pop);
        find = pop.querySelector('input'); list = pop.querySelector('.cc-list');
        find.addEventListener('input', function () { draw(true); });
        find.addEventListener('keydown', function (e) {
            if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); if (shown.length) mark((at + (e.key === 'ArrowDown' ? 1 : shown.length - 1)) % shown.length); }
            else if (e.key === 'Enter') { e.preventDefault(); if (!e.isComposing && shown[at]) choose(shown[at]); }
            else if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close(true); }
            else if (e.key === 'Tab') { e.preventDefault(); close(true); }
        });
        list.addEventListener('mousedown', function (e) { e.preventDefault(); });
        list.addEventListener('click', function (e) { var o = e.target.closest('[data-i]'); if (o) choose(shown[+o.dataset.i]); });
    }

    function draw(searching) {
        var q = find.value.trim().toLowerCase(), num = q.replace(/^\+/, '');
        shown = all.filter(function (c) {
            if (!q) return true;
            if (/^\d+$/.test(num)) return c.code.indexOf(num) === 0;
            return (c.name + ' ' + c.q).toLowerCase().indexOf(q) >= 0;
        });
        list.textContent = '';
        var cur = -1;
        shown.forEach(function (c, i) {
            var on = c.code === btn.dataset.code && c.name === btn.dataset.name;
            if (on) cur = i;
            var o = document.createElement('div');
            o.className = 'cc-row' + (on ? ' is-on' : ''); o.id = 'cc-o' + i; o.dataset.i = i;
            o.setAttribute('role', 'option'); o.setAttribute('aria-selected', String(on));
            [['span', c.name], ['span', '+' + c.code]].forEach(function (x) { var s = document.createElement(x[0]); s.textContent = x[1]; o.appendChild(s); });
            list.appendChild(o);
        });
        if (!shown.length) { var p = document.createElement('p'); p.className = 'cc-none'; p.textContent = '没有找到，换个名字或区号试试'; list.appendChild(p); }
        mark(searching ? (shown.length ? 0 : -1) : (cur >= 0 ? cur : 0));
    }

    function mark(i) {
        at = i;
        [].forEach.call(list.querySelectorAll('.cc-row'), function (o, n) { o.classList.toggle('is-at', n === i); if (n === i) o.scrollIntoView({ block: 'nearest' }); });
        find.setAttribute('aria-activedescendant', i >= 0 ? 'cc-o' + i : '');
    }

    function place() {
        if (!btn) return;
        if (!btn.isConnected) { close(); return; }
        var r = btn.parentNode.getBoundingClientRect(), w = Math.min(280, innerWidth - 16), h = pop.offsetHeight;
        pop.style.width = w + 'px';
        pop.style.left = Math.max(8, Math.min(r.left, innerWidth - w - 8)) + 'px';
        pop.style.top = (r.bottom + 4 + h <= innerHeight - 8 || r.top - 4 - h < 8 ? Math.max(8, Math.min(r.bottom + 4, innerHeight - h - 8)) : r.top - 4 - h) + 'px';
    }

    async function open(b) {
        try { await load(); } catch (e) { toast(e.message, true); return; }
        if (!pop) build();
        btn = b;
        b.setAttribute('aria-expanded', 'true');
        find.value = '';
        pop.hidden = false;
        draw();
        place();
        find.focus({ preventScroll: true });
    }

    function close(refocus) {
        if (!btn) return;
        var b = btn; btn = null;
        pop.hidden = true;
        b.setAttribute('aria-expanded', 'false');
        if (refocus) b.focus();
    }

    function choose(c) {
        var b = btn;
        set(b, c.code, c.name);
        close(true);
        b.dispatchEvent(new CustomEvent('cc-change', { bubbles: true, detail: c }));
    }

    document.addEventListener('click', function (e) {
        var b = e.target.closest('.cc-btn');
        if (b) { if (btn === b) close(); else { close(); open(b); } return; }
        if (btn && !pop.contains(e.target)) close();
    });
    window.addEventListener('resize', place);
    window.addEventListener('scroll', function (e) { if (btn && !pop.contains(e.target)) place(); }, true);

    // 直接粘贴 +52 55… 时，自动换成那个国家，框里只留本地号码
    document.addEventListener('change', async function (e) {
        var b = e.target.matches('.cc-num input[type=tel]') && e.target.parentNode.querySelector('.cc-btn');
        if (!b || !/^\s*(\+|00)/.test(e.target.value)) return;
        try { await load(); } catch (err) { return; }
        var s = split(e.target.value);
        if (!s) return;
        if (s.country.code !== b.dataset.code) set(b, s.country.code, s.country.name);
        e.target.value = s.local;
    });

    return { load: load, set: set, byCode: byCode };
})();
