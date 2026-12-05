import json,sys
for f in sys.argv[1:]:
    t=open(f).read(); objs=[]; depth=0; start=None
    for i,ch in enumerate(t):
        if ch=='{':
            if depth==0: start=i
            depth+=1
        elif ch=='}':
            depth-=1
            if depth==0 and start is not None:
                try: objs.append(json.loads(t[start:i+1]))
                except Exception: pass
    for d in objs:
        if 'label' not in d: continue
        print('###', d['label'], d.get('version',''), d.get('error',''))
        if 'error' in d and 'stderr' in d: print('   ', d['stderr'][-300:].replace('\n',' | ')); continue
        for k in ('normal','minimize','minimizedKeepAlive','restore','offscreen','covered'):
            v=d.get(k,{})
            if 'error' in v: print('  ',k,'ERROR',v['error'][:120]); continue
            b=v.get('bounds') or {}
            print('  %-18s state=%-9s pos=%s,%s raf=%s cast=%s %s' % (k, b.get('windowState',''), b.get('left',''), b.get('top',''), v.get('noViewerRafFps', v.get('rafFps')), v.get('screencastFps', ''), ('captured=%s after=%s'%(v.get('capturedFrames'),v.get('noViewerRafFpsAfterStop'))) if k=='minimizedKeepAlive' else ''))
