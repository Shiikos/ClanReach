// 邮箱表单：我的邮箱和管理员分配邮箱共用。
(function () {
    // wireMailbox(表单, 保存地址, 保存后做什么)
    window.wireMailbox = function (form, url, done) {
        var el = form.elements, tip = form.querySelector('[data-tip-box]'), box = form.querySelector('[data-error]'), chips = form.querySelectorAll('[data-preset]');
        chips.forEach(function (b) {
            if (b.dataset.host && b.dataset.host === el.smtp_host.value) b.classList.add('is-on');
            b.addEventListener('click', function () {
                chips.forEach(function (x) { x.classList.toggle('is-on', x === b); });
                tip.textContent = b.dataset.tip; tip.hidden = false;
                if (!b.dataset.host) { form.querySelector('details').open = true; el.smtp_host.focus(); return; }
                el.smtp_host.value = b.dataset.host; el.smtp_port.value = b.dataset.port;
                el.smtp_security.value = b.dataset.sec; el.smtp_auth.value = b.dataset.auth;
                el.imap_host.value = b.dataset.imap; el.imap_port.value = 993;
                el.from.focus();
            });
        });
        // 换邮箱时，跟着邮箱走的用户名也换
        var last = el.from.value;
        el.from.addEventListener('change', function () {
            [el.smtp_user, el.imap_user].forEach(function (i) { if (i.value === last) i.value = el.from.value; });
            last = el.from.value;
        });
        form.addEventListener('submit', async function (e) {
            e.preventDefault();
            var btn = form.querySelector('button:not([type=button])'), data = {};
            ['from', 'smtp_pass', 'smtp_host', 'smtp_security', 'smtp_auth', 'smtp_user', 'imap_host', 'imap_user', 'imap_pass'].forEach(function (k) { data[k] = el[k].value; });
            data.smtp_port = +el.smtp_port.value || 0; data.imap_port = +el.imap_port.value || 0; data.save_to_sent = el.save_to_sent.checked;
            box.hidden = true;
            busy(btn, true, '正在测试…');
            try {
                var d;
                try { d = await sensitive(function () { return api.post(url, data); }); } catch (err) {
                    if (!err.data || !err.data.can_skip || !confirm(err.message + '\n\n还是先保存吗？')) throw err;
                    data.skip_test = true;
                    d = await sensitive(function () { return api.post(url, data); });
                }
                toast(d.message); done(d);
            } catch (err) { box.textContent = err.message; box.hidden = false; }
            busy(btn, false);
        });
    };

    var mine = document.getElementById('mailbox-form');
    if (mine) wireMailbox(mine, '/api/mailbox', function () { setTimeout(function () { location.reload(); }, 700); });

    var test = document.getElementById('mailbox-test');
    if (test) test.addEventListener('click', async function () {
        busy(test, true, '发送中');
        try { toast((await api.post('/api/mailbox/test')).message); } catch (err) { toast(err.message, true); }
        busy(test, false);
    });

    // 每天的上限：我的邮箱和管理员代设共用。post 返回保存请求。
    window.wireLimit = function (form, post, done) {
        form.addEventListener('submit', async function (e) {
            e.preventDefault();
            var btn = form.querySelector('button:not([type=button])'), el = form.elements;
            busy(btn, true, '保存中');
            try {
                var d = await post({ daily_limit: +el.daily_limit.value || 0, warmup: el.warmup.checked });
                toast(d.message); done(d);
            } catch (err) { toast(err.message, true); }
            busy(btn, false);
        });
    };
    var limit = document.getElementById('limit-form');
    if (limit) wireLimit(limit, function (b) { return api.post('/api/mailbox/limit', b); }, function () { setTimeout(function () { location.reload(); }, 700); });

    // 检查发信域名。记录是从外面查来的，全部转义。
    var dom = document.getElementById('domain-form'), out = document.getElementById('domain-result');
    var DOMAIN_STATE = { ok: ['正常', 'tag-ok'], warn: ['要改', 'tag-warn'], missing: ['没有设置', 'tag-bad'], unknown: ['没法确认', 'tag-muted'] };
    if (dom) dom.addEventListener('submit', async function (e) {
        e.preventDefault();
        var btn = dom.querySelector('button');
        busy(btn, true, '正在查');
        try {
            var d = await api.post('/api/mailbox/domain-check', { selector: dom.elements.selector.value });
            out.innerHTML = '<p class="small">域名：<b style="overflow-wrap:anywhere">' + esc(d.domain) + '</b></p>' + (d.note ? '<p class="small">' + esc(d.note) + '</p>' : '') +
                (d.items || []).map(function (i) {
                    var s = DOMAIN_STATE[i.state] || DOMAIN_STATE.unknown;
                    return '<div class="soft-box stack-sm" style="overflow-wrap:anywhere"><div class="row" style="gap:8px"><b>' + esc(i.name) + '</b><span class="tag ' + s[1] + '">' + s[0] + '</span></div>' +
                        '<div class="small">' + esc(i.result) + '</div><div class="small muted">' + esc(i.effect) + '</div>' +
                        (i.fix ? '<div class="small"><b>怎么做：</b>' + esc(i.fix) + '</div>' : '') +
                        (i.record ? '<details class="small"><summary>查到的记录</summary><code style="white-space:pre-wrap">' + esc(i.record) + '</code></details>' : '') + '</div>';
                }).join('');
            out.hidden = false;
        } catch (err) { toast(err.message, true); }
        busy(btn, false);
    });

    var sig = document.getElementById('signature-form');
    if (sig) sig.addEventListener('submit', async function (e) {
        e.preventDefault();
        try { toast((await api.post('/api/mailbox/signature', { sender_name: sig.elements.sender_name.value, signature: sig.elements.signature.value })).message); } catch (err) { toast(err.message, true); }
    });
})();
