"""Runs only via the existing dedicated Coder shell, in /work."""
import base64
import difflib
import fcntl
import hashlib
import io
import json
import os
import resource
import secrets
import stat
import subprocess
import sys
import tempfile

def require(ok, message):
    if not ok:
        print(message)
        sys.exit(1)

def inspect_file(data, page, region):
    if data.startswith(b'%PDF-'):
        require(not any(region), 'region is only available on images')
        require(1 <= page <= 10000, 'select one PDF page from 1 to 10000')
        require(os.access('/usr/bin/pdftotext', os.X_OK), 'PDF text requires optional poppler-utils in this project container')
        # Limit the converter, including output with a highly compressed source.
        with tempfile.TemporaryFile(dir='/tmp') as out:
            resource.setrlimit(resource.RLIMIT_FSIZE, (1 << 20, 1 << 20))
            p = subprocess.run(['/usr/bin/pdftotext', '-f', str(page), '-l', str(page), '-', '-'],
                               input=data, stdout=out, stderr=subprocess.DEVNULL, timeout=6)
            require(p.returncode == 0, 'PDF page unavailable, encrypted, invalid or too large')
            out.seek(0)
            text = out.read(4097)
            return dict(page=page, text=text[:4096].decode('utf8','replace').strip(),
                        truncated=len(text)>4096, inspection='extracted text only, no OCR or visual verification')
    require(page == 1, 'page applies only to PDF')
    try:
        from PIL import Image
    except ImportError:
        if not any(region) and data.startswith(b'\x89PNG\r\n\x1a\n') and data[12:16] == b'IHDR' and len(data)>=24:
            return dict(width=int.from_bytes(data[16:20],'big'),height=int.from_bytes(data[20:24],'big'),
                        inspection='PNG header only. Install optional Pillow in project for samples')
        require(False, 'image sampling requires optional Pillow in this project container')
    im = Image.open(io.BytesIO(data), formats=['PNG','JPEG','WEBP'])
    require(im.width*im.height<=12000000, 'image exceeds 12 megapixels')
    full_size, fmt = im.size, im.format
    if any(region):
        x,y,w,h = region
        require(x+w<=im.width and y+h<=im.height, 'region exceeds image')
        im = im.crop((x,y,x+w,y+h))
    pixels = im.convert('RGBA').resize((4,4), Image.Resampling.BOX)
    return dict(format=fmt, size=full_size, region=region if any(region) else 'whole image', inspection='4x4 averaged RGBA, row major, no semantic verification',
                samples=[list(pixels.getpixel((x,y))) for y in range(4) for x in range(4)])

def run(a):
    resource.setrlimit(resource.RLIMIT_AS,(384<<20,384<<20))
    flags = os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK
    parent = os.open('/work', flags | os.O_DIRECTORY)
    *dirs, name = a['path'].split('/')
    for component in dirs:
        parent = os.open(component, flags | os.O_DIRECTORY, dir_fd=parent)
    fd = os.open(name, flags, dir_fd=parent)
    op = a['action']
    change = op in ('apply','undo')
    if change:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    st = os.fstat(fd)
    require(stat.S_ISREG(st.st_mode) and st.st_nlink == 1 and not st.st_mode & 0o7000, 'ordinary single-link file required')
    limit = 8<<20 if op == 'inspect' else 1<<20
    require(st.st_size<=limit,'file too large')
    data = open(fd,'rb',closefd=False).read(limit+1)
    require(len(data)==st.st_size, 'file changed')
    revision = hashlib.sha256(data).hexdigest()
    require(not a['revision'] or a['revision']==revision, 'stale revision, read again')
    if op=='inspect':
        return dict(revision=revision, **inspect_file(data,a['start'],a['region']))
    require(b'\0' not in data, 'binary file')
    text = data.decode('utf8')
    if op=='read':
        start = a['start']
        lines = text.split('\n')
        block = '\n'.join(lines[start-1:start-1+a['count']])
        return dict(revision=revision,start=start,lines=len(lines),text=block[:4096],truncated=len(block)>4096)
    require(revision==a['revision'], 'stale revision, read again')
    old,new = a['old'],a['new']
    if op=='preview':
        offset = text.find(old)
        require(offset>=0 and text.find(old,offset+1)<0,'old text must match exactly once')
    else:
        offset = a['offset']
        require(text.startswith(old,offset),'stale patch')
    changed = text[:offset]+new+text[offset+len(old):]
    output = changed.encode()
    require(len(output)<=limit,'result too large')
    after = hashlib.sha256(output).hexdigest()
    if op=='preview':
        # Restrict diff work to the lines touched, even for repetitive megabyte files.
        lo = text.rfind('\n',0,offset)+1
        hi = text.find('\n',offset+len(old))
        hi = len(text) if hi<0 else hi+1
        before = text[lo:hi]
        replacement = text[lo:offset]+new+text[offset+len(old):hi]
        require(max(len(before),len(replacement))<=4096,'affected lines too long for preview')
        def lines(block):
            return [line if line.endswith('\n') else line+'\n\\ No newline at end\n'
                    for line in block.splitlines(True)]
        diff = ''.join(difflib.unified_diff(lines(before),lines(replacement),'before','after'))
        return dict(revision=revision,after=after,offset=offset,line=text.count('\n',0,lo)+1,diff=diff)
    require(after==a['after'],'unexpected result revision')
    temp = '.raygent-'+secrets.token_hex(12)
    tmp = os.open(temp,os.O_WRONLY|os.O_CREAT|os.O_EXCL,0o600,dir_fd=parent)
    try:
        with os.fdopen(tmp,'wb') as f:
            f.write(output)
            f.flush()
            os.fchmod(f.fileno(),stat.S_IMODE(st.st_mode))
            os.fsync(f.fileno())
        current = os.stat(name,dir_fd=parent,follow_symlinks=False)
        require(os.path.samestat(st,current) and st.st_ctime_ns==current.st_ctime_ns and
                os.pread(fd,limit+1,0)==data,'concurrent change, read again')
        os.replace(temp,name,src_dir_fd=parent,dst_dir_fd=parent)
    finally:
        try:
            os.unlink(temp,dir_fd=parent)
        except FileNotFoundError:
            pass
    return dict(revision=after)

try:
    print(json.dumps(run(json.loads(base64.b64decode(sys.argv[1]))),ensure_ascii=False))
except Exception as e:
    print('Project operation failed:',type(e).__name__)
    sys.exit(1)
