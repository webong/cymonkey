import test from 'node:test';
import assert from 'node:assert/strict';
import {execFileSync,spawn} from 'node:child_process';
import {createServer} from 'node:http';
import {createInterface} from 'node:readline';
import {readFile,mkdtemp,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import puppeteer from 'puppeteer-core';

test('recorded video drives a granted Board simulator session', {timeout:60000}, async () => {
  const tmp=await mkdtemp(join(tmpdir(),'cymy-motion-'));
  let browser, board, server;
  try {
    const clip=join(tmp,'cue.webm');
    // Two seconds still, two alternating frames, then two seconds still.
    execFileSync('ffmpeg',['-loglevel','error','-f','lavfi','-i',
      "nullsrc=s=96x64:r=10:d=6,geq=lum='if(between(N,20,39),235*mod(N,2),16)':cb=128:cr=128",
      '-c:v','libvpx','-deadline','realtime',clip]);
    const source=await readFile('res/browser-helper/dist/video-motion.js');
    const bytes=await readFile(clip);
    server=createServer((req,res)=>{
      if(req.url==='/motion.js'){res.setHeader('Content-Type','application/javascript');res.end(source);}
      else if(req.url==='/cue.webm'){res.setHeader('Content-Type','video/webm');res.end(bytes);}
      else{res.setHeader('Content-Type','text/html');res.end('<video muted preload="auto" src="/cue.webm"></video>');}
    });
    await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));
    execFileSync('go',['build','-o',join(tmp,'board'),'./tests/haptic-simulator']);
    board=spawn(join(tmp,'board'),[],{stdio:['pipe','pipe','inherit']});
    const lines=createInterface({input:board.stdout})[Symbol.asyncIterator]();
    const invoke=async action=>{
      board.stdin.write(JSON.stringify(action)+'\n');
      const {value,done}=await lines.next();
      assert.equal(done,false);
      return JSON.parse(value);
    };
    browser=await puppeteer.launch({executablePath:process.env.CYMONKEY_CHROME_BIN,headless:true});
    const page=await browser.newPage();
    await page.exposeFunction('boardPulse',invoke);
    await page.goto('http://127.0.0.1:'+server.address().port);
    await page.evaluate(async()=>{
      const {createVideoMotionSession}=await import('/motion.js');
      const v=document.querySelector('video');window.trace=[];window.failures=[];
      window.session=createVideoMotionSession(v,{maxIntensity:.5,onSample:s=>window.sample=s,
        onError:e=>window.failures.push(String(e)),invoke:async a=>{
          const sent=performance.now(),r=await window.boardPulse(a);
          window.trace.push({level:r.intensity,sent,ack:performance.now(),t:v.currentTime,cue:window.sample?.mediaTime});
        }});
      window.session.start();await v.play();
    });
    await page.waitForFunction(()=>window.trace.some(e=>e.level>.2),{timeout:9000});
    await page.evaluate(()=>document.querySelector('video').pause());
    await page.waitForFunction(()=>window.trace.at(-1)?.level===0);
    assert.equal((await invoke({capability:'haptic.status'})).intensity,0);
    const before=await page.evaluate(()=>window.trace.length);
    await page.evaluate(async()=>{
      const v=document.querySelector('video');const seeked=new Promise(r=>v.addEventListener('seeked',r,{once:true}));
      v.currentTime=1;await seeked;v.playbackRate=1.5;await window.session.setIntensity(.25);await v.play();
    });
    await page.waitForFunction(n=>window.trace.slice(n).some(e=>e.level>.15),{timeout:6000},before);
    await page.evaluate(()=>window.session.stop());
    const {trace,failures}=await page.evaluate(()=>({trace:window.trace,failures:window.failures}));
    assert.deepEqual(failures,[]);assert.equal(trace.at(-1).level,0);
    const active=trace.filter(e=>e.level>.1),later=trace.slice(before);
    assert(active.every(e=>e.level<=.5 && e.cue>=2 && e.cue<=4.1));
    assert(later.every(e=>e.level<=.25));assert(later.some(e=>e.t<1.9 && e.level===0));
    assert.equal((await invoke({capability:'haptic.status'})).intensity,0);
    console.log('First motion at %s s. Maximum simulator round trip %s ms.',active[0].cue.toFixed(3),Math.max(...active.map(e=>e.ack-e.sent)).toFixed(1));
  } finally {
    try {await browser?.close();} finally {board?.stdin.end();server?.close();await rm(tmp,{recursive:true,force:true});}
  }
});
