let quill;

// 把邮件 HTML 放进编辑器只能走这里：模板、活动大家共用，内容不可信，要先清洗。
function setMailHTML(q, html) {
    q.root.innerHTML = sanitizeHTML(html);
}

function initEmailEditor(opts) {
    if (typeof sanitizeHTML !== 'function' || !canSanitize()) {
        // 清洗脚本没加载就不打开编辑器，也不许提交，免得执行脚本或把信存坏。
        const msg = '安全组件没加载，暂时不能写信。请刷新页面再试';
        document.getElementById('editor').textContent = msg;
        document.addEventListener('submit', (e) => { e.preventDefault(); e.stopPropagation(); toast(msg, true); }, true);
        throw new Error(msg);
    }
    quill = new Quill('#editor', {
        theme: 'snow',
        placeholder: (opts && opts.placeholder) || '在此输入邮件内容，可使用上方工具栏设置格式...',
        modules: {
            toolbar: (opts && opts.toolbar) || [
                [{ 'header': [1, 2, 3, false] }],
                ['bold', 'italic', 'underline', 'strike'],
                [{ 'color': [] }, { 'background': [] }],
                [{ 'list': 'ordered' }, { 'list': 'bullet' }],
                [{ 'align': [] }],
                ['link', 'clean']
            ]
        }
    });

    if (opts && opts.initialHTML) {
        setMailHTML(quill, opts.initialHTML);
    }

    document.getElementById('insert-image-btn').addEventListener('click', function() {
        document.getElementById('image-input').click();
    });

    document.getElementById('insert-eml-btn').addEventListener('click', function() {
        document.getElementById('eml-input').click();
    });

    document.getElementById('image-input').addEventListener('change', async function() {
        const file = this.files[0];
        if (!file) return;
        this.value = '';

        const range = quill.getSelection(true);
        const index = range ? range.index : quill.getLength();

        const formData = new FormData();
        formData.append('file', file);

        try {
            const resp = await fetch('/api/upload/image', { method: 'POST', body: formData });
            const data = await resp.json();
            if (!resp.ok) {
                alert(data.error || '图片上传失败');
                return;
            }
            quill.insertEmbed(index, 'image', data.url);
            quill.setSelection(index + 1);
        } catch (e) {
            alert('上传失败: ' + e.message);
        }
    });

    document.getElementById('eml-input').addEventListener('change', async function() {
        const file = this.files[0];
        if (!file) return;
        this.value = '';

        const range = quill.getSelection(true);
        const index = range ? range.index : quill.getLength();

        const formData = new FormData();
        formData.append('file', file);

        try {
            const resp = await fetch('/api/upload/eml', { method: 'POST', body: formData });
            const data = await resp.json();
            if (!resp.ok) {
                alert(data.error || 'EML 解析失败');
                return;
            }
            quill.clipboard.dangerouslyPasteHTML(index, sanitizeHTML(data.html));
        } catch (e) {
            alert('上传失败: ' + e.message);
        }
    });
}

function getEditorHTML() {
    if (!quill) return '';
    return quill.root.innerHTML;
}
