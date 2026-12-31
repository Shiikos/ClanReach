// 用户管理。
(function () {
    var $ = function (s) { return document.querySelector(s); };
    function later() { setTimeout(function () { location.reload(); }, 800); }
    function showLink(title, url) {
        $('#link-title').textContent = title; $('#link-url').value = url;
        $('#link-box').hidden = false; $('#link-box').scrollIntoView({ block: 'center' });
    }
    $('#link-copy').addEventListener('click', async function () {
        $('#link-url').select();
        try { await navigator.clipboard.writeText($('#link-url').value); } catch (e) { document.execCommand('copy'); }
        toast('已复制');
    });

    var form = $('#invite-form'), open = $('#invite-btn');
    function toggle(on) { form.hidden = !on; open.setAttribute('aria-expanded', String(on)); if (on) form.elements.name.focus(); }
    open.addEventListener('click', function () { toggle(form.hidden); });
    form.querySelector('[data-cancel]').addEventListener('click', function () { toggle(false); });
    form.addEventListener('submit', async function (e) {
        e.preventDefault();
        var box = form.querySelector('[data-error]'), f = form.elements; box.hidden = true;
        try {
            var d = await sensitive(function () { return api.post('/api/users/invite', { name: f.name.value, email: f.email.value, role: f.role.value }); });
            showLink('给 ' + f.name.value + ' 的邀请链接，' + d.days + ' 天内有效', d.url);
            form.reset(); toggle(false);
        } catch (err) { box.textContent = err.message; box.hidden = false; }
    });
    document.querySelectorAll('[data-revoke]').forEach(function (b) {
        b.addEventListener('click', async function () {
            try { toast((await sensitive(function () { return api.post('/api/users/invite/revoke', { id: b.dataset.revoke }); })).message); later(); } catch (err) { toast(err.message, true); }
        });
    });

    document.querySelectorAll('tr[data-user]').forEach(function (row) {
        var id = row.dataset.user, name = row.dataset.name, panel = $('tr[data-panel="' + id + '"]'), more = row.querySelector('[data-more]');
        more.addEventListener('click', function () { panel.hidden = !panel.hidden; more.setAttribute('aria-expanded', String(!panel.hidden)); });
        async function run(path, body) {
            try {
                var d = await sensitive(function () { return api.post('/api/users/' + id + '/' + path, body); });
                if (d.url) { showLink('给 ' + name + ' 的重置密码链接，24 小时内有效', d.url); return; }
                toast(d.message); later();
            } catch (err) { toast(err.message, true); }
        }
        panel.querySelectorAll('[data-do]').forEach(function (b) {
            b.addEventListener('click', function () {
                if (b.dataset.do === 'mailbox') { assign(); return; }
                if (b.dataset.ask && !confirm(b.dataset.ask)) return;
                run(b.dataset.do, b.dataset.body ? JSON.parse(b.dataset.body) : {});
            });
        });
        var limit = panel.querySelector('[data-limit]');
        if (limit) wireLimit(limit, function (b) { return sensitive(function () { return api.post('/api/users/' + id + '/mailbox/limit', b); }); }, later);
        var role = panel.querySelector('[data-role]'), was = role.value;
        role.addEventListener('change', function () {
            if (!confirm('把 ' + name + ' 改成「' + role.selectedOptions[0].text + '」？')) { role.value = was; return; }
            run('role', { role: role.value }).then(function () { role.value = was; });
        });
        var to = panel.querySelector('[data-transfer]');
        to.addEventListener('change', function () {
            if (to.value && confirm('把 ' + name + ' 的全部轮次转给 ' + to.selectedOptions[0].text + '？以后这些轮次从 ' + to.selectedOptions[0].text + ' 的邮箱发。')) run('transfer', { to: +to.value });
            to.value = '';
        });
        panel.querySelectorAll('[data-hand]').forEach(function (s) {
            s.addEventListener('change', function () {
                if (s.value && confirm('把 ' + name + ' 的 ' + s.dataset.what + '转给 ' + s.selectedOptions[0].text + '？')) run(s.dataset.hand, { to: +s.value });
                s.value = '';
            });
        });
        function assign() {
            var box = panel.querySelector('.soft-box');
            if (box.querySelector('[data-assign]')) return;
            box.append($('#mailbox-tpl').content.cloneNode(true));
            var f = box.querySelector('[data-assign]');
            f.querySelector('[data-title]').textContent = '给 ' + name + ' 分配邮箱';
            f.querySelector('[data-note]').textContent = '分配后 ' + name + ' 可以用它收发信，但不能改，也看不到密码。';
            f.querySelector('[data-cancel]').addEventListener('click', function () { f.remove(); });
            wireMailbox(f, '/api/users/' + id + '/mailbox', later);
            f.elements.from.focus();
        }
    });
})();
