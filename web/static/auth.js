// 登录、退出和修改密码。
(function () {
    // 提交表单时用 JSON 发，出错显示在表单里。
    function wire(form, box, send) {
        if (!form) return;
        form.addEventListener('submit', async function (e) {
            e.preventDefault();
            var btn = form.querySelector('button');
            box.hidden = true;
            busy(btn, true, '请稍候…');
            try {
                await send();
            } catch (err) {
                box.textContent = err.message;
                box.hidden = false;
                form.querySelectorAll('input[type=password]').forEach(function (i) { i.value = ''; });
                form.querySelector('input[type=password]').focus();
            }
            busy(btn, false);
        });
    }

    // 敏感操作：服务端说要先确认身份时，弹出密码框，确认后再做一次。
    window.sensitive = async function (fn) {
        try { return await fn(); } catch (err) {
            if (!err.data || !err.data.verify) throw err;
            await askVerify();
            return fn();
        }
    };
    // 浏览器的 Passkey 接口用二进制，和服务端之间用 base64url 传。
    function bin(s) {
        var t = atob(s.replace(/-/g, '+').replace(/_/g, '/')), a = new Uint8Array(t.length);
        for (var i = 0; i < t.length; i++) a[i] = t.charCodeAt(i);
        return a.buffer;
    }
    function txt(buf) {
        var s = '';
        new Uint8Array(buf).forEach(function (x) { s += String.fromCharCode(x); });
        return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
    }
    var canPasskey = !!window.PublicKeyCredential;
    function denied(err) {
        if (err.name === 'InvalidStateError') return new Error('这台设备已经加过 Passkey 了');
        if (err.name === 'NotAllowedError' || err.name === 'AbortError') return new Error('没有完成，可能是取消了或等太久');
        if (err.name === 'SecurityError') return new Error('现在的网址和 Passkey 绑定的域名对不上');
        return err;
    }
    async function passkeyGet(opts) {
        var o = opts.publicKey;
        o.challenge = bin(o.challenge);
        (o.allowCredentials || []).forEach(function (c) { c.id = bin(c.id); });
        try { var c = await navigator.credentials.get({ publicKey: o }); } catch (err) { throw denied(err); }
        var r = c.response;
        return { id: c.id, rawId: txt(c.rawId), type: c.type, clientExtensionResults: c.getClientExtensionResults(), authenticatorAttachment: c.authenticatorAttachment || undefined,
            response: { clientDataJSON: txt(r.clientDataJSON), authenticatorData: txt(r.authenticatorData), signature: txt(r.signature), userHandle: r.userHandle ? txt(r.userHandle) : undefined } };
    }
    async function passkeyCreate(opts) {
        var o = opts.publicKey;
        o.challenge = bin(o.challenge); o.user.id = bin(o.user.id);
        (o.excludeCredentials || []).forEach(function (c) { c.id = bin(c.id); });
        try { var c = await navigator.credentials.create({ publicKey: o }); } catch (err) { throw denied(err); }
        var r = c.response;
        return { id: c.id, rawId: txt(c.rawId), type: c.type, clientExtensionResults: c.getClientExtensionResults(), authenticatorAttachment: c.authenticatorAttachment || undefined,
            response: { clientDataJSON: txt(r.clientDataJSON), attestationObject: txt(r.attestationObject), transports: r.getTransports ? r.getTransports() : [] } };
    }

    function askVerify() {
        return new Promise(function (ok, no) {
            var d = document.createElement('dialog');
            d.className = 'modal'; d.style.width = 'min(400px, calc(100vw - 32px))';
            d.innerHTML = '<form class="modal-body stack"><h2>先确认是你本人</h2><p class="small muted">确认后 10 分钟内不会再问。</p>' +
                '<div class="alert alert-warn small" role="alert" hidden></div>' +
                '<label class="field">登录密码<input type="password" class="input" name="password" autocomplete="current-password" required></label>' +
                '<div class="row" style="gap:8px"><button class="btn btn-primary btn-sm">确认</button>' + (canPasskey ? '<button type="button" class="btn btn-outline btn-sm" data-passkey>用 Passkey 确认</button>' : '') +
                '<button type="button" class="btn btn-ghost btn-sm" data-close>取消</button></div></form>';
            document.body.appendChild(d);
            var f = d.querySelector('form'), box = d.querySelector('[role=alert]'), done = false;
            async function run(fn) {
                box.hidden = true;
                try { await fn(); done = true; d.close(); } catch (err) { box.textContent = err.message; box.hidden = false; f.password.value = ''; }
            }
            f.addEventListener('submit', function (e) {
                e.preventDefault();
                run(function () { return api.post('/api/account/verify', { password: f.password.value }); });
            });
            if (canPasskey) d.querySelector('[data-passkey]').addEventListener('click', function () {
                run(async function () { await api.post('/api/account/verify/passkey/finish', { credential: await passkeyGet(await api.post('/api/account/verify/passkey/begin')) }); });
            });
            d.querySelector('[data-close]').addEventListener('click', function () { d.close(); });
            d.addEventListener('close', function () { d.remove(); done ? ok() : no(new Error('没有确认身份，操作取消了')); });
            d.showModal();
        });
    }

    var pkLogin = document.getElementById('passkey-login');
    if (pkLogin && !canPasskey) pkLogin.hidden = true;
    if (pkLogin) pkLogin.addEventListener('click', async function () {
        var form = document.getElementById('login-form'), box = document.getElementById('login-error');
        box.hidden = true;
        try {
            var cred = await passkeyGet(await api.post('/auth/passkey/begin', { email: form.email.value }));
            location.replace((await api.post('/auth/passkey/finish', { credential: cred, next: form.dataset.next })).next);
        } catch (err) { box.textContent = err.message; box.hidden = false; }
    });

    var pkAdd = document.getElementById('passkey-add');
    if (pkAdd) pkAdd.addEventListener('click', async function () {
        if (!canPasskey) { toast('这个浏览器不支持 Passkey', true); return; }
        try {
            var opts = await sensitive(function () { return api.post('/api/account/passkeys/begin'); });
            var cred = await passkeyCreate(opts);
            toast((await api.post('/api/account/passkeys/finish', { name: document.getElementById('passkey-name').value, credential: cred })).message);
            setTimeout(function () { location.reload(); }, 700);
        } catch (err) { toast(err.message, true); }
    });
    document.querySelectorAll('[data-rename]').forEach(function (b) {
        b.addEventListener('click', async function () {
            var name = prompt('新名字', b.dataset.name);
            if (!name) return;
            try { await api.post('/api/account/passkeys/' + b.dataset.rename + '/name', { name: name }); location.reload(); } catch (err) { toast(err.message, true); }
        });
    });
    // 删除、解绑、移除密码：先问一句，再确认身份
    // 客户面板也用 data-account（店铺编号），只认带提问的按钮。
    document.querySelectorAll('[data-account][data-ask]').forEach(function (b) {
        b.addEventListener('click', async function () {
            if (!confirm(b.dataset.ask)) return;
            try { toast((await sensitive(function () { return api.post(b.dataset.account); })).message); setTimeout(function () { location.reload(); }, 700); } catch (err) { toast(err.message, true); }
        });
    });
    document.querySelectorAll('[data-link]').forEach(function (b) {
        b.addEventListener('click', async function () {
            try { location.href = (await sensitive(function () { return api.post('/api/account/oauth/' + b.dataset.link + '/link'); })).url; } catch (err) { toast(err.message, true); }
        });
    });
    // 设置里的第三方登录
    document.querySelectorAll('.js-sso').forEach(function (f) {
        var el = f.elements, box = f.querySelector('[data-error]');
        function sync() { f.querySelectorAll('[data-kind]').forEach(function (x) { x.hidden = x.dataset.kind !== el.kind.value; x.style.display = x.hidden ? 'none' : ''; }); }
        el.kind.addEventListener('change', sync); sync();
        var cb = f.querySelector('[data-callback]');
        cb.addEventListener('click', function () { cb.select(); });
        f.addEventListener('submit', async function (e) {
            e.preventDefault();
            var d = { enabled: el.enabled.checked }, btn = f.querySelector('button:not([type=button])');
            ['key', 'name', 'kind', 'issuer', 'client_id', 'client_secret', 'scopes', 'auth_url', 'token_url', 'userinfo_url', 'subject_field', 'email_field'].forEach(function (k) { d[k] = el[k].value; });
            box.hidden = true; busy(btn, true, '正在检查…');
            try { toast((await sensitive(function () { return api.post('/api/settings/sso', d); })).message); setTimeout(function () { location.reload(); }, 700); } catch (err) { box.textContent = err.message; box.hidden = false; }
            busy(btn, false);
        });
    });

    var login = document.getElementById('login-form');
    wire(login, document.getElementById('login-error'), async function () {
        var d = await api.post('/login', { email: login.email.value, password: login.password.value, next: login.dataset.next });
        location.replace(d.next);
    });

    var pw = document.getElementById('password-form');
    wire(pw, document.getElementById('password-error'), async function () {
        if (pw.elements['new'].value !== pw.again.value) throw new Error('两次输入的新密码不一样');
        var d = await api.post('/api/account/password', { current: pw.elements.current.value, 'new': pw.elements['new'].value });
        pw.reset();
        toast(d.message);
    });

    document.querySelectorAll('[data-logout]').forEach(function (b) {
        b.addEventListener('click', async function () {
            try {
                location.replace((await api.post('/logout')).next);
            } catch (err) { toast(err.message, true); }
        });
    });
})();
