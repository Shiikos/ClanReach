// 客户页：勾选、批量操作、右侧详情和单独写信。
(function () {
    const $ = (s, r) => (r || document).querySelector(s);
    const $$ = (s, r) => Array.from((r || document).querySelectorAll(s));
    const side = $('#side');

    // ---------- 弹出菜单 ----------
    document.addEventListener('click', (e) => {
        const btn = e.target.closest('.js-menu, .js-intent-menu, .js-contact-menu');
        $$('.menu').forEach((m) => { if (!btn || m !== btn.nextElementSibling) m.hidden = true; });
        if (btn) { const m = btn.nextElementSibling; m.hidden = !m.hidden; }
        syncExpanded();
    });
    function syncExpanded() { $$('.js-menu[aria-expanded]').forEach((b) => b.setAttribute('aria-expanded', String(!b.nextElementSibling.hidden))); }
    document.addEventListener('keydown', (e) => {
        if (e.key !== 'Escape') return;
        const m = $$('.menu').find((x) => !x.hidden);
        if (!m) return;
        m.hidden = true; syncExpanded();
        m.previousElementSibling.focus();
    });

    // ---------- 筛选面板 ----------
    // 点选项会重新载入页面；面板开着就带上 panel=1（展开了全部州是 2），载入后还开着，焦点也回到刚点的那一项。
    const panel = $('#filter-panel'), panelBtn = $('#filter-btn'), moreBtn = $('#more-states');
    const focusKey = 'cust-filter-focus';
    function setPanel(open) { panel.hidden = !open; panelBtn.setAttribute('aria-expanded', String(open)); }
    function setMore(open) {
        if (!moreBtn) return;
        moreBtn.parentElement.classList.toggle('show-all', open);
        moreBtn.setAttribute('aria-expanded', String(open));
        moreBtn.textContent = open ? '收起 ▴' : moreBtn.dataset.more;
    }
    function panelState() { return panel.hidden ? '' : (moreBtn && moreBtn.getAttribute('aria-expanded') === 'true' ? '2' : '1'); }
    panelBtn.addEventListener('click', () => setPanel(panel.hidden));
    if (moreBtn) moreBtn.addEventListener('click', () => setMore(moreBtn.getAttribute('aria-expanded') !== 'true'));
    $$('a.js-keep').forEach((a) => a.addEventListener('click', () => {
        const u = new URL(a.href);
        if (panelState()) u.searchParams.set('panel', panelState());
        a.href = u.pathname + u.search;
        try { sessionStorage.setItem(focusKey, a.dataset.k || ''); } catch (e) { /* 存不了就不还原焦点 */ }
    }));
    $('#cust-search').addEventListener('submit', function () {
        if (!panelState()) return;
        const i = document.createElement('input');
        i.type = 'hidden'; i.name = 'panel'; i.value = panelState();
        this.appendChild(i);
    });
    panel.addEventListener('keydown', (e) => {
        if (e.key === 'Escape') { setPanel(false); panelBtn.focus(); }
        if (e.key === ' ' && e.target.matches('a.opt')) { e.preventDefault(); e.target.click(); }
    });
    (function restorePanel() {
        const q = new URLSearchParams(location.search), state = q.get('panel');
        if (state === '2') setMore(true);
        // 地址里不留 panel，刷新或分享出去的链接是干净的。
        if (state) { q.delete('panel'); const s = q.toString(); history.replaceState(history.state, '', location.pathname + (s ? '?' + s : '')); }
        let k = '';
        try { k = sessionStorage.getItem(focusKey) || ''; sessionStorage.removeItem(focusKey); } catch (e) { /* 同上 */ }
        const a = state && k && $$('a.opt').find((x) => x.dataset.k === k);
        if (a) a.focus({ preventScroll: true });
    })();

    // ---------- 给新一轮选客户 ----------
    // 网址带 pick 才是在选；勾选跟着这一轮存，换筛选、搜索都不丢。
    const pick = (function () {
        const id = new URLSearchParams(location.search).get('pick');
        if (!id) return null;
        const draft = RoundDraft.get(id);
        if (!draft) {
            // 那一轮已经发了，或者链接是别处来的：当成平时的客户页。
            const u = new URL(location.href);
            u.searchParams.delete('pick');
            location.replace(u.pathname + u.search);
            return null;
        }
        const picked = new Set(RoundDraft.picked(id));
        if (draft.name) $('#pick-name').textContent = '「' + draft.name + '」';
        $('#pick-line').hidden = false;
        // 这一页里回到客户列表的链接都带上 pick。
        $$('main a').forEach((a) => {
            const u = new URL(a.href, location.href);
            if (u.origin === location.origin && u.pathname === '/customers') { u.searchParams.set('pick', id); a.href = u.pathname + u.search; }
        });
        const hidden = document.createElement('input');
        hidden.type = 'hidden'; hidden.name = 'pick'; hidden.value = id;
        $('#cust-search').appendChild(hidden);
        const save = () => { try { RoundDraft.setPicked(id, [...picked]); } catch (e) { toast('勾选没存下来，换筛选前请先点「选好了」', true); } };
        const show = () => {
            $$('.row-check').forEach((c) => { c.checked = picked.has(+c.value); });
            syncBulk();
        };
        $('#pick-cancel').addEventListener('click', () => { location.href = RoundDraft.wizardURL(id, draft.accountIds); });
        $('#pick-done').addEventListener('click', () => { location.href = RoundDraft.wizardURL(id, [...picked]); });
        $('#pick-clear').addEventListener('click', () => { picked.clear(); save(); show(); });
        // 点浏览器后退回来时页面可能是旧的，按最新的勾选重画。
        window.addEventListener('pageshow', (e) => {
            if (!e.persisted) return;
            picked.clear(); RoundDraft.picked(id).forEach((x) => picked.add(x)); show();
        });
        return {
            show,
            sync: () => {
                $$('.row-check').forEach((c) => { if (c.checked) picked.add(+c.value); else picked.delete(+c.value); });
                save();
                $('#pick-bar').hidden = picked.size === 0;
                $('#pick-n').textContent = picked.size;
            },
        };
    })();

    // ---------- 勾选 ----------
    function checked() { return $$('.row-check:checked'); }
    function ids() { return checked().map((c) => +c.value); }
    function syncBulk() {
        const n = checked().length;
        $('#bulk-bar').hidden = n === 0 || !!pick;
        if (pick) pick.sync();
        $('#bulk-n').textContent = n;
        $$('.row-check').forEach((c) => c.closest('tr').classList.toggle('is-checked', c.checked));
        const all = $$('.row-check');
        $('#check-all').checked = all.length > 0 && n === all.length;
    }
    $$('.row-check').forEach((c) => c.addEventListener('change', syncBulk));
    $('#check-all').addEventListener('change', function () { $$('.row-check').forEach((c) => { c.checked = this.checked; }); syncBulk(); });
    if (pick) pick.show();
    $('#bulk-clear').addEventListener('click', () => { $$('.row-check').forEach((c) => { c.checked = false; }); syncBulk(); });
    $('#bulk-export').addEventListener('click', () => { location.href = '/api/customers/export?ids=' + ids().join(','); });
    $('#bulk-delete').addEventListener('click', async () => {
        const n = ids().length;
        if (!confirm('删除这 ' + n + ' 家店和它们的联系人？发过的信和统计不受影响，这一步不能恢复。')) return;
        try { const d = await api.post('/api/customers/delete', { account_ids: ids() }); toast(d.message || '已删除'); setTimeout(() => location.reload(), 600); }
        catch (e) { toast(e.message, true); }
    });
    $$('[data-bulk-intent]').forEach((b) => b.addEventListener('click', async () => {
        try { await api.post('/api/customers/intent', { account_ids: ids(), level: b.dataset.bulkIntent }); toast('已改成意向' + b.dataset.bulkIntent); setTimeout(() => location.reload(), 600); }
        catch (e) { toast(e.message, true); }
    }));
    $$('[data-bulk-owner]').forEach((b) => b.addEventListener('click', async () => {
        const list = ids();
        if (list.length > 1 && !confirm('把这 ' + list.length + ' 家' + (b.dataset.bulkOwner === '0' ? '改成没有负责人' : '分给 ' + b.textContent) + '？')) return;
        try { const d = await api.post('/api/customers/owner', { account_ids: list, user_id: +b.dataset.bulkOwner }); toast(d.message); setTimeout(() => location.reload(), 600); }
        catch (e) { toast(e.message, true); }
    }));
    $('#bulk-enrich').addEventListener('click', async function () {
        const list = ids();
        if (!list.length) return;
        if (!confirm('给这 ' + list.length + ' 家补资料：' + FILL_ASK + '每家几秒，确定吗？')) return;
        await fillMany(list, this);
    });
    const FILL_ASK = '先看官网，没有官网或打不开的用店名和地址去搜，地址、电话对得上才填。补上空着的店名、国家城市、店铺类型和 Instagram；TO 是 info@ 这类公共邮箱、官网上有个人邮箱的，换成个人邮箱。';
    // 一家一家补信息：只补空着的，找不到、核对不上的不编。
    async function fillMany(list, btn) {
        let done = 0, got = 0, fail = 0;
        busy(btn, true, '补全中 0/' + list.length);
        for (const id of list) {
            try { const d = await api.post('/api/customers/' + id + '/store-info'); if (d.filled && d.filled.length) got++; done++; }
            catch (e) { fail++; }
            btn.innerHTML = '<span class="spin"></span>补全中 ' + (done + fail) + '/' + list.length;
        }
        busy(btn, false);
        toast('看了 ' + done + ' 家，' + got + ' 家补上了信息' + (fail ? '，' + fail + ' 家出错' : ''), fail > 0);
        setTimeout(() => location.reload(), 1200);
    }
    // 「补全这 N 家」：缺资料的补信息，没评级的由 AI 评级。都在后台跑，这里只看进度，关掉或刷新页面都不影响。
    let fillLine = $('#fill-line');
    document.addEventListener('click', async (e) => {
        const btn = e.target.closest('#fill-missing');
        if (!btn) return;
        const nFill = +btn.dataset.fill, nGrade = +btn.dataset.grade, ask = [];
        if (nFill) ask.push(nFill + ' 家资料没查全：' + FILL_ASK);
        if (nGrade) ask.push(nGrade + ' 家没评级：AI 看官网和网上的资料，评成 A、B、C、D。已经有评级的不会动。');
        if (!confirm(ask.join('\n\n') + '\n\n在后台进行，每家几秒到 1 分钟；对方忙的时候会自动放慢。确定吗？')) return;
        busy(btn, true, '正在开始');
        try {
            const d = await api.post('/api/fill-missing');
            if (!d.active) { location.reload(); return; }
            fillLine.innerHTML = '<span class="spin" aria-hidden="true"></span><span class="js-fill-progress"></span>';
            watchFill(d);
        } catch (err) { busy(btn, false); toast(err.message, true); }
    });
    function watchFill(d) {
        if (d) $('.js-fill-progress', fillLine).textContent = '补全中 ' + d.done + '/' + d.total + '。' + (d.slow ? '对方有点忙，已自动放慢，会接着跑。' : '在后台进行，可以关掉页面。') + (d.trouble ? d.trouble + '。' : '');
        setTimeout(async () => {
            let now;
            try { now = await api.get('/api/fill-missing'); } catch (e) { watchFill(d); return; }
            if (!d || now.graded !== d.graded || now.failed !== d.failed) refreshGrades();
            if (now.active) { watchFill(now); return; }
            const got = now.filled + ' 家补上了信息，' + now.graded + ' 家评好了级' + (now.failed ? '，' + now.failed + ' 家没评出来' : '') + '。';
            const msg = now.stopped ? '停下来了：' + now.stop_reason + '，还有 ' + now.stopped + ' 家没做。' + got : '处理完 ' + now.total + ' 家：' + got;
            await finishFill(msg + (now.failed ? '没评出来的点开看原因，可以自己选。' : ''), now.stopped > 0);
            toast(msg, now.failed + now.stopped > 0);
        }, 4000);
    }
    // 跑完后换成最新的那一行：还有没做的，按钮就又出来，可以接着点。
    async function finishFill(msg, stopped) {
        fillLine.textContent = msg;
        try {
            const r = await fetch(location.pathname.startsWith('/customers/') ? '/customers' + location.search : location.href);
            const line = $('#fill-line', new DOMParser().parseFromString(await r.text(), 'text/html'));
            if (!line || !$('#fill-missing', line)) return;
            fillLine.replaceWith(line);
            fillLine = line;
            // 停下来的原因新的那一行里已经写了。
            if (!stopped) line.insertAdjacentHTML('afterbegin', '<span>' + esc(msg) + '</span>');
        } catch (e) { /* 没换成不要紧，刷新页面就有 */ }
    }
    if (fillLine && fillLine.dataset.active) watchFill();

    // ---------- 右侧面板 ----------
    let queue = [], qi = 0;
    async function openPanel(id, push) {
        side.hidden = false;
        side.innerHTML = '<div class="loading small muted"><span class="spin"></span> 载入中…</div>';
        $$('#cust-table tr').forEach((tr) => tr.classList.toggle('is-sel', tr.dataset.id === String(id)));
        try {
            const r = await fetch('/customers/' + id + '?partial=1');
            if (!r.ok) throw new Error(await r.text());
            side.innerHTML = await r.text();
            bindPanel();
            if (push) history.pushState({ id }, '', '/customers/' + id + location.search);
            if (window.innerWidth <= 1100) side.scrollIntoView({ behavior: 'smooth', block: 'start' });
        } catch (e) { side.innerHTML = '<p class="small danger-text">载入失败：' + esc(e.message) + '</p>'; }
    }
    $$('[data-open]').forEach((a) => a.addEventListener('click', (e) => { if (e.metaKey || e.ctrlKey) return; e.preventDefault(); queue = []; openPanel(a.dataset.open, true); }));
    window.addEventListener('popstate', () => { const m = location.pathname.match(/\/customers\/(\d+)/); if (m) openPanel(m[1], false); else side.hidden = true; });

    $('#bulk-send').addEventListener('click', () => {
        const names = checked().map((c) => c.dataset.name);
        side.hidden = false;
        side.innerHTML = '<div class="stack"><div class="row between"><h2 style="font-size:18px">给 ' + names.length + ' 家发信</h2><button type="button" class="icon-btn js-panel-close" aria-label="关闭">✕</button></div>' +
            '<div class="small muted" style="line-height:1.6">' + esc(names.join('、')) + '</div>' +
            '<a class="choice-card" href="/campaigns/new?account_ids=' + ids().join(',') + '"><span class="t">同一封信发给他们</span><span class="d">进入写信页，名单已填好。可以让 AI 起草，每家自动换名字和开头。</span></a>' +
            '<button type="button" class="choice-card" id="each-btn"><span class="t">每家单独写一封</span><span class="d">AI 按每家的情况和往来记录分别起草，你逐封看、改、发。适合三五家重点客户。</span></button></div>';
        side.querySelector('.js-panel-close').addEventListener('click', closePanel);
        $('#each-btn').addEventListener('click', async () => { queue = ids(); qi = 0; await openPanel(queue[0], false); openCompose(); });
        if (window.innerWidth <= 1100) side.scrollIntoView({ behavior: 'smooth' });
    });
    function closePanel() { side.hidden = true; queue = []; $$('#cust-table tr').forEach((tr) => tr.classList.remove('is-sel')); if (/\/customers\/\d+/.test(location.pathname)) history.pushState({}, '', '/customers' + location.search); }

    function bindPanel() {
        const cp = $('#cp');
        if (!cp) return;
        const id = cp.dataset.account;
        cp.querySelector('.js-panel-close').addEventListener('click', closePanel);
        $$('[data-intent]', cp).forEach((b) => b.addEventListener('click', async () => {
            try { await api.post('/api/customers/intent', { account_ids: [+id], level: b.dataset.intent }); toast('已改成意向' + b.dataset.intent); refreshRow(id); openPanel(id, false); }
            catch (e) { toast(e.message, true); }
        }));
        const rescore = cp.querySelector('.js-rescore');
        rescore.addEventListener('click', async () => {
            busy(rescore, true, '分析中');
            try { await api.post('/api/customers/' + id + '/rescore'); toast('分析好了'); openPanel(id, false); refreshRow(id); }
            catch (e) { busy(rescore, false); toast(e.message, true); }
        });
        const rep = cp.querySelector('.js-report');
        if (rep) rep.addEventListener('click', () => runReport(rep.dataset.contact, rep));
        const savedRep = cp.querySelector('.js-saved-report');
        if (savedRep) savedRep.addEventListener('click', async () => {
            try {
                const d = await api.get('/api/customers/' + id + '/research');
                $('#report-body').innerHTML = '';
                renderAIMarkdown(d.result || '', 'report-body');
                if (d.at) $('#report-body').insertAdjacentHTML('afterbegin', '<p class="small muted">调研时间：' + esc(d.at) + '</p>');
                $('#report-modal').showModal();
            } catch (e) { toast(e.message, true); }
        });
        const fill = cp.querySelector('.js-fill');
        if (fill) fill.addEventListener('click', async () => {
            busy(fill, true, '正在查');
            try { const d = await api.post('/api/customers/' + id + '/store-info'); toast(d.message); openPanel(id, false); refreshRow(id); }
            catch (e) { busy(fill, false); toast(e.message, true); }
        });
        cp.querySelector('.js-edit').addEventListener('click', () => { $('#cp-edit').hidden = false; $('#cp-info').hidden = true; });
        cp.querySelector('.js-edit-cancel').addEventListener('click', () => { $('#cp-edit').hidden = true; $('#cp-info').hidden = false; });
        $('#cp-edit').addEventListener('submit', async (e) => {
            e.preventDefault();
            const body = Object.fromEntries(new FormData(e.target).entries());
            try { await api.post('/api/customers/' + id, body); toast('已保存'); openPanel(id, false); refreshRow(id); }
            catch (err) { toast(err.message, true); }
        });
        const formData = (f) => {
            const d = Object.fromEntries(new FormData(f).entries());
            Object.keys(d).forEach((k) => { d[k] = String(d[k]).trim(); });
            if ($('.js-wa', f).hidden) d.whatsapp = ''; // 空 = 和电话是同一个号码
            return d;
        };
        // 电话和 WhatsApp 默认是一个号码，点小字才分开填。
        const setWA = (f, on) => {
            $('.js-wa', f).hidden = !on;
            $('.js-phone-label', f).textContent = on ? '电话' : '电话 / WhatsApp';
            $('.js-wa-toggle', f).textContent = on ? 'WhatsApp 和电话一样' : 'WhatsApp 是另一个号码？';
        };
        $$('.contact-form', cp).forEach((f) => {
            const wasOn = !$('.js-wa', f).hidden;
            const codes = $$('.cc-btn', f).map((b) => [b, b.dataset.code, b.dataset.name]);
            $('.js-wa-toggle', f).addEventListener('click', () => {
                const on = $('.js-wa', f).hidden;
                setWA(f, on);
                (on ? f.whatsapp : f.phone).focus();
            });
            f.addEventListener('reset', () => { setWA(f, wasOn); codes.forEach((c) => CC.set(...c)); });
        });
        const addForm = $('#cp-add-contact');
        const addOpen = cp.querySelector('.js-add-contact-open');
        const closeAdd = () => { addForm.reset(); addForm.hidden = true; addOpen.hidden = false; };
        addOpen.addEventListener('click', () => { addOpen.hidden = true; addForm.hidden = false; addForm.email.focus(); });
        addForm.querySelector('.js-add-contact-cancel').addEventListener('click', closeAdd);
        addForm.addEventListener('keydown', (e) => { if (e.key === 'Escape') { e.stopPropagation(); closeAdd(); } });
        addForm.addEventListener('submit', async (e) => {
            e.preventDefault();
            const btn = addForm.querySelector('[type=submit]');
            const d = formData(addForm);
            if (!d.email) { addForm.email.focus(); return; }
            btn.disabled = true;
            try { await api.post('/api/customers/' + id + '/contacts', d); toast('已添加'); openPanel(id, false); refreshRow(id); }
            catch (err) { btn.disabled = false; toast(err.message, true); }
        });
        $$('[data-c-edit]', cp).forEach((b) => b.addEventListener('click', () => {
            const f = cp.querySelector('[data-c-form="' + b.dataset.cEdit + '"]');
            const row = b.closest('.contact-row');
            const m = b.closest('.menu'); if (m) m.hidden = true;
            if (!f) return;
            row.hidden = true; f.hidden = false; f.email.focus();
        }));
        $$('[data-c-form]', cp).forEach((f) => {
            const row = f.previousElementSibling;
            const cancel = () => { f.reset(); f.hidden = true; if (row) row.hidden = false; };
            f.querySelector('.js-c-cancel').addEventListener('click', cancel);
            f.addEventListener('keydown', (e) => { if (e.key === 'Escape') { e.stopPropagation(); cancel(); } });
            f.addEventListener('submit', async (e) => {
                e.preventDefault();
                const d = formData(f);
                if (!d.email) { f.email.focus(); return; }
                try { await api.post('/api/contacts/' + f.dataset.cForm, d); toast('已保存'); openPanel(id, false); refreshRow(id); }
                catch (err) { toast(err.message, true); }
            });
        });
        bindGrade(cp, id);
        $$('.js-dealer-set', cp).forEach((b) => b.addEventListener('click', async () => {
            const on = b.dataset.dealer === '1';
            try { await api.post('/api/customers/' + id + '/dealer', { on }); toast(on ? '已标为老客户' : '已改成新店'); openPanel(id, false); refreshRow(id); }
            catch (e) { toast(e.message, true); }
        }));
        $$('.js-owner', cp).forEach((b) => b.addEventListener('click', async () => {
            try { const d = await api.post('/api/customers/owner', { account_ids: [+id], user_id: +b.dataset.owner }); toast(d.message); openPanel(id, false); refreshRow(id); }
            catch (e) { toast(e.message, true); }
        }));
        $$('[data-c-to]', cp).forEach((b) => b.addEventListener('click', async () => {
            try { await api.post('/api/contacts/' + b.dataset.cTo + '/to'); toast('已设为 TO，以后这家店发给 TO、其他人抄送'); openPanel(id, false); refreshRow(id); }
            catch (e) { toast(e.message, true); }
        }));
        $$('[data-c-cc]', cp).forEach((b) => b.addEventListener('change', async () => {
            try { await api.post('/api/contacts/' + b.dataset.cCc + '/cc', { on: b.checked }); toast(b.checked ? '这个人会收到抄送' : '这个人以后不收信'); }
            catch (e) { b.checked = !b.checked; toast(e.message, true); }
        }));
        $$('[data-c-split]', cp).forEach((b) => b.addEventListener('click', async () => {
            if (!confirm('把这个联系人拆出去，单独成一家店？')) return;
            try { const d = await api.post('/api/contacts/' + b.dataset.cSplit + '/split'); toast('已拆分'); setTimeout(() => { location.href = d.redirect || '/customers'; }, 500); }
            catch (e) { toast(e.message, true); }
        }));
        $$('[data-c-del]', cp).forEach((b) => b.addEventListener('click', async () => {
            if (!confirm('删除这个联系人？')) return;
            try { const d = await api.del('/api/contacts/' + b.dataset.cDel); toast('已删除'); if (d.redirect) location.href = d.redirect; else openPanel(id, false); }
            catch (e) { toast(e.message, true); }
        }));
        const notes = cp.querySelector('.js-notes');
        let saved = notes.value;
        notes.addEventListener('blur', async () => {
            if (notes.value === saved) return;
            try { await api.post('/api/customers/' + id + '/notes', { notes: notes.value }); saved = notes.value; toast('备注已保存'); }
            catch (e) { toast(e.message, true); }
        });
        const dnc = cp.querySelector('.js-dnc');
        dnc.addEventListener('click', async () => {
            const on = dnc.dataset.on === '1';
            if (on && !confirm('以后不再给这家的所有邮箱发信（群发和自动跟进都会跳过）？')) return;
            try { const d = await api.post('/api/customers/' + id + '/dnc', { on }); toast(d.message); openPanel(id, false); refreshRow(id); }
            catch (e) { toast(e.message, true); }
        });
        cp.querySelector('.js-compose').addEventListener('click', () => { queue = []; openCompose(); });
    }

    async function runReport(contactId, btn) {
        busy(btn, true, 'AI 调研中');
        try {
            const d = await api.post('/api/contacts/' + contactId + '/analyze');
            $('#report-body').innerHTML = '';
            renderAIMarkdown(d.result || '', 'report-body');
            if (d.applied_note) $('#report-body').insertAdjacentHTML('afterbegin', '<p class="alert alert-success">' + esc(d.applied_note) + '</p>');
            $('#report-body').insertAdjacentHTML('afterbegin', '<p class="small muted">已存下，以后 AI 给这家写信时会用上。</p>');
            $('#report-modal').showModal();
        } catch (e) { toast(e.message, true); }
        busy(btn, false);
    }
    $('#report-modal [data-close]').addEventListener('click', () => { $('#report-modal').close(); const cp = $('#cp'); if (cp) openPanel(cp.dataset.account, false); });

    // 评级：自己选的马上生效；「AI 评级」在后台评，评好了只换评级和 AI 看法，正在填的东西不动。
    function bindGrade(cp, id) {
        const box = $('.js-grade-box', cp);
        $$('.js-grade', box).forEach((b) => b.addEventListener('click', async () => {
            try {
                const d = await api.post('/api/customers/' + id + '/grade', { grade: b.dataset.grade });
                toast('评为 ' + d.grade + '，已固定');
                swapGrade(cp, id); refreshRow(id);
            } catch (e) { toast(e.message, true); }
        }));
        const ai = $('.js-ai-grade', box);
        if (ai) ai.addEventListener('click', async () => {
            try { await api.post('/api/customers/' + id + '/ai-grade'); swapGrade(cp, id); refreshRow(id); }
            catch (e) { toast(e.message, true); }
        });
        if (box.hasAttribute('data-busy')) pollGrade(cp, id);
    }
    // cp 换成别家、关掉或在写信时就不再问。
    function pollGrade(cp, id) {
        setTimeout(async () => {
            if (!cp.isConnected) return;
            let d;
            try { d = await api.get('/api/customers/' + id + '/grade'); } catch (e) { pollGrade(cp, id); return; }
            if (d.busy) { pollGrade(cp, id); return; }
            if (d.failed) toast('AI 没评出来', true); else if (d.grade) toast('AI 评为 ' + d.grade);
            swapGrade(cp, id); refreshRow(id);
        }, 2500);
    }
    async function swapGrade(cp, id) {
        try {
            const r = await fetch('/customers/' + id + '?partial=1');
            if (!r.ok || !cp.isConnected) return;
            const doc = new DOMParser().parseFromString(await r.text(), 'text/html');
            ['.js-grade-box', '.js-grade-err', '.js-ai-view'].forEach((s) => { $(s, cp).replaceWith($(s, doc)); });
            bindGrade(cp, id);
        } catch (e) { toast('评级没刷新，重新点开这家看看', true); }
    }
    // 一键补评时，列表里评好的逐家显示出来。
    async function refreshGrades() {
        try {
            const r = await fetch(location.pathname.startsWith('/customers/') ? '/customers' + location.search : location.href);
            const doc = new DOMParser().parseFromString(await r.text(), 'text/html');
            const fresh = new Map(Array.from(doc.querySelectorAll('#cust-table tr[data-id]')).map((tr) => [tr.dataset.id, $('.grade-cell', tr)]));
            // 在「未评」筛选下，评好的店已经不在新列表里，单独问一下评成了什么。
            for (const tr of $$('#cust-table tr[data-id]')) {
                const cell = $('.grade-cell', tr), now = fresh.get(tr.dataset.id);
                if (now) { cell.innerHTML = now.innerHTML; continue; }
                if ($('.tag', cell)) continue;
                const d = await api.get('/api/customers/' + tr.dataset.id + '/grade');
                if (d.grade) cell.innerHTML = '<span class="tag tag-grade-' + d.grade + '">' + d.grade + '</span> <span class="tiny muted" title="AI 评的">AI</span>';
            }
        } catch (e) { /* 列表没刷新不要紧，刷新页面就有 */ }
    }

    async function refreshRow(id) {
        // 列表这一行的意向和店名跟着变：简单起见整页刷新列表部分。
        try {
            const r = await fetch(location.pathname.startsWith('/customers/') ? '/customers' + location.search : location.href);
            const doc = new DOMParser().parseFromString(await r.text(), 'text/html');
            // 改了评级、老客户这些，数量也跟着变。只换文字，链接和展开状态不动。
            [['#cust-total', ''], ['#cust-seg', ' .opt-n'], ['#filter-panel', ' .opt-n']].forEach(([box, sel]) => {
                const from = Array.from(doc.querySelectorAll(box + sel)), to = $$(box + sel);
                if (from.length === to.length) to.forEach((el, i) => { el.textContent = from[i].textContent; });
            });
            const row = doc.querySelector('#cust-table tr[data-id="' + id + '"]');
            const cur = document.querySelector('#cust-table tr[data-id="' + id + '"]');
            if (row && cur) { cur.children[1].innerHTML = row.children[1].innerHTML; cur.children[2].innerHTML = row.children[2].innerHTML; cur.children[3].innerHTML = row.children[3].innerHTML; cur.children[4].innerHTML = row.children[4].innerHTML; if (row.children[5] && cur.children[5]) cur.children[5].innerHTML = row.children[5].innerHTML; if (row.children[6] && cur.children[6]) cur.children[6].innerHTML = row.children[6].innerHTML; cur.querySelector('[data-open]').addEventListener('click', (e) => { e.preventDefault(); openPanel(id, true); }); }
        } catch (e) { /* 列表没刷新不要紧 */ }
    }

    // ---------- 单独写信 ----------
    function openCompose() {
        const cp = $('#cp');
        if (!cp) return;
        const id = cp.dataset.account;
        const tpl = $('#cp-compose-tpl', cp);
        side.innerHTML = '';
        side.appendChild(tpl.content.cloneNode(true));
        const box = $('#cp-compose');
        $('.js-c-name', box).textContent = cp.dataset.name;
        const skip = $('.js-c-skip', box);
        if (queue.length > 1) { skip.hidden = false; skip.textContent = '跳过，下一家（' + (qi + 1) + '/' + queue.length + '）'; }
        skip.addEventListener('click', nextInQueue);
        $('.js-compose-close', box).addEventListener('click', () => { queue = []; openPanel(id, false); });
        const toSel = $('.js-c-to', box);
        $$('[data-c-ai]', box).forEach((b) => b.addEventListener('click', async () => {
            const intent = $('.js-c-intent', box).value.trim();
            if (!intent) { toast('先写一句想说什么', true); $('.js-c-intent', box).focus(); return; }
            busy(b, true, 'AI 在写');
            try {
                const d = await api.post('/api/customers/' + id + '/compose', { intent, style: b.dataset.cAi, email: toSel ? toSel.value : '' });
                $('.js-c-subject', box).value = d.subject; $('.js-c-body', box).value = d.body;
            } catch (e) { toast(e.message, true); }
            busy(b, false);
        }));
        const when = $('.js-c-when', box);
        const modeSel = $('.js-c-mode', box);
        modeSel.addEventListener('change', () => {
            const m = modeSel.value;
            if (m === 'draft') { send('draft'); modeSel.value = ''; return; }
            when.hidden = !(m === 'schedule' || m === 'sto');
        });
        async function send(mode, btn) {
            const subject = $('.js-c-subject', box).value.trim(), body = $('.js-c-body', box).value.trim();
            if (!subject || !body) { toast('主题和正文都要写', true); return; }
            const files = $('.att-box', box);
            if (AttachBox.uploading(files)) { toast('附件还没传完，等一下再点', true); return; }
            if (mode === 'now' && !confirm('现在发给这家？')) return;
            if (btn) busy(btn, true, '处理中');
            try {
                const d = await api.post('/api/customers/' + id + '/send', { email: toSel ? toSel.value : '', subject, body, mode, at: $('.js-c-at', box).value, attachments: AttachBox.ids(files) });
                toast(d.message);
                if (queue.length > 1 && qi < queue.length - 1) nextInQueue(); else { queue = []; openPanel(id, false); refreshRow(id); }
            } catch (e) { toast(e.message, true); if (btn) busy(btn, false); }
        }
        $('.js-c-send', box).addEventListener('click', function () { send('now', this); });
        $('.js-c-send2', box).addEventListener('click', function () { send(modeSel.value, this); });
        $('.js-c-intent', box).focus();
    }
    async function nextInQueue() {
        qi++;
        if (qi >= queue.length) { queue = []; toast('都写完了'); return; }
        await openPanel(queue[qi], false);
        openCompose();
    }

    // ---------- 导入 ----------
    $('#open-import').addEventListener('click', () => $('#import-excel').click());
    $('#import-excel').addEventListener('change', async function () {
        const f = this.files[0];
        if (!f) return;
        const fd = new FormData(); fd.append('excel', f);
        try { const d = await api.post('/api/customers/import', fd); toast(d.message || '导入好了'); setTimeout(() => location.reload(), 900); }
        catch (e) { toast(e.message, true); }
        this.value = '';
    });

    if ($('#cp')) bindPanel();
})();
