// 各页面共用的小工具。
(function () {
    var toastTimer = null;
    window.toast = function (msg, bad) {
        var el = document.getElementById('app-toast');
        if (!el) {
            el = document.createElement('div');
            el.id = 'app-toast';
            el.className = 'toast';
            el.setAttribute('role', 'status');
            el.setAttribute('aria-live', 'polite');
            document.body.appendChild(el);
        }
        el.textContent = msg;
        el.classList.toggle('bad', !!bad);
        el.hidden = false;
        clearTimeout(toastTimer);
        toastTimer = setTimeout(function () { el.hidden = true; }, bad ? 6000 : 3500);
    };

    window.esc = function (s) {
        return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
            return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
        });
    };

    async function readBody(resp) {
        var text = await resp.text();
        var data = null;
        try { data = text ? JSON.parse(text) : {}; } catch (e) { data = { error: text.slice(0, 200) }; }
        if (!resp.ok) {
            var err = new Error((data && (data.error || data.message)) || ('请求失败（' + resp.status + '）'));
            err.data = data;
            throw err;
        }
        return data;
    }

    window.api = {
        get: async function (url) { return readBody(await fetch(url, { credentials: 'same-origin' })); },
        post: async function (url, body) {
            var opts = { method: 'POST', credentials: 'same-origin' };
            if (body instanceof FormData) {
                opts.body = body;
            } else if (body !== undefined) {
                opts.headers = { 'Content-Type': 'application/json' };
                opts.body = JSON.stringify(body);
            }
            return readBody(await fetch(url, opts));
        },
        del: async function (url) { return readBody(await fetch(url, { method: 'DELETE', credentials: 'same-origin' })); }
    };

    // 按钮转圈：busy(btn, true, '处理中…')
    window.busy = function (btn, on, label) {
        if (!btn) return;
        if (on) {
            btn.dataset.label = btn.dataset.label || btn.innerHTML;
            btn.disabled = true;
            btn.innerHTML = '<span class="spin" aria-hidden="true"></span>' + esc(label || '处理中…');
        } else {
            btn.disabled = false;
            if (btn.dataset.label) btn.innerHTML = btn.dataset.label;
            delete btn.dataset.label;
        }
    };

    // 分段按钮 / 选择卡片：同一组里点一个就高亮一个。
    document.addEventListener('click', function (e) {
        var opt = e.target.closest('[data-pick]');
        if (!opt) return;
        var group = opt.closest('[data-pick-group]');
        if (!group) return;
        group.querySelectorAll('[data-pick]').forEach(function (b) {
            var on = b === opt;
            b.classList.toggle('is-on', on);
            if (b.hasAttribute('aria-pressed')) b.setAttribute('aria-pressed', on ? 'true' : 'false');
            if (b.getAttribute('role') === 'radio') b.setAttribute('aria-checked', on ? 'true' : 'false');
        });
        var target = group.dataset.pickGroup;
        if (target) {
            var input = document.getElementById(target);
            if (input) { input.value = opt.dataset.pick; input.dispatchEvent(new Event('change', { bubbles: true })); }
        }
    });

    // 二次确认的按钮：data-confirm="确定删除？"
    document.addEventListener('click', function (e) {
        var b = e.target.closest('[data-confirm]');
        if (b && !window.confirm(b.dataset.confirm)) { e.preventDefault(); e.stopImmediatePropagation(); }
    }, true);
})();
