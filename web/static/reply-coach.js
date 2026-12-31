// 「AI 优化」结果：规则检查打分 + AI 改写的易回复版本，可一键替换当前邮件。
function replyCheckHTML(check, title) {
    if (!check) return '';
    var color = check.score >= 80 ? 'var(--success)' : (check.score >= 60 ? '#b45309' : 'var(--danger, #c62828)');
    var html = '<div style="margin-bottom:12px;"><strong>' + escText(title) + '</strong> ' +
        '<span style="font-size:20px;font-weight:700;color:' + color + ';">' + check.score + '</span> / 100' +
        ' <span class="hint" style="margin-left:8px;">约 ' + check.words + ' 词</span></div>';
    if (check.issues && check.issues.length) {
        html += '<ul style="margin:0 0 8px 18px;padding:0;">' + check.issues.map(function (i) { return '<li>' + escText(i) + '</li>'; }).join('') + '</ul>';
    }
    if (check.good && check.good.length) {
        html += '<div class="hint" style="margin:0 0 8px;">做得好：' + check.good.map(escText).join('，') + '</div>';
    }
    return html;
}

function renderReplyCoach(data) {
    var box = document.getElementById('analyze-content');
    var html = replyCheckHTML(data.check, '当前版本回复友好度');
    if (data.ai_error) {
        html += '<div class="alert alert-warning" style="margin-top:12px;">AI 改写没成功：' + escText(data.ai_error) + '</div>';
    } else if (data.html_body) {
        html += '<hr style="margin:16px 0;border:none;border-top:1px solid var(--border-color);">' +
            replyCheckHTML(data.new_check, 'AI 改写版回复友好度') +
            '<div style="margin:8px 0;"><strong>主题：</strong>' + escText(data.subject) + '</div>' +
            '<div style="border:1px solid var(--border-color);border-radius:8px;padding:12px 16px;background:#fff;">' + sanitizeHTML(data.html_body) + '</div>' +
            '<div style="margin-top:12px;display:flex;gap:12px;align-items:center;flex-wrap:wrap;">' +
            '<button type="button" class="btn btn-primary btn-sm" id="apply-rewrite-btn">使用这个版本</button>' +
            '<span class="hint" style="margin:0;">会替换上面的主题和正文，替换后还可以再手动修改。</span></div>';
    }
    box.innerHTML = html;
    document.getElementById('analyze-result').style.display = 'block';
    var apply = document.getElementById('apply-rewrite-btn');
    if (apply) {
        apply.addEventListener('click', function () {
            document.getElementById('subject').value = data.subject;
            if (typeof quill !== 'undefined' && quill) {
                setMailHTML(quill, data.html_body);
            }
            apply.disabled = true;
            apply.textContent = '已替换';
        });
    }
}
