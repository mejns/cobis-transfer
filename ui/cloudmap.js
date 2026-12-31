// CoBiS – Cloud-Animation (ab 0.9.12) der Cloud-Ansicht in Empfänger, Beobachter und Sender.
// Links die Stationen (grob geografisch, ohne Karte), in der Mitte die CoBiS-Cloud als Plasma-Kugel,
// rechts die CoBiS-Datenbank; Kugel und Ströme wie in der mit Jonas abgestimmten Vorschau
// (entwurf/cloud_vorschau_alt.html). Für schwache Rechner:
//   • Leuchtschein der Ströme als eine gemeinsame, einmal weichgezeichnete Ebene statt shadowBlur
//     je Strich (gleiches Ergebnis, viel schneller bei vielen Stationen).
//   • Farbtexte zwischengespeichert, Deckkraft über globalAlpha.
//   • Pause, wenn die Ansicht nicht sichtbar ist; Abstufung nur bei dauerhaft langsamer Bildrate
//     (erst Auflösung, dann 30 Bilder/s).
//   • Punkte der Kugel gesammelt über WebGL (ab 0.9.27): ein Zeichenaufruf statt bis zu 3.000.
// Läuft ohne Internet; Daten kommen von /api/cloudmap.
(function(){
"use strict";
const STATIONS = [
 ["S1","Greifswalder Oie",13.92,54.25],["S2","Mellum",8.15,53.72],["S3","Geltinger Birk",9.98,54.75],
 ["S4","Helgoland",7.89,54.18],["S5","Hallig Süderoog",8.60,54.43],["S6","Fehmarn",11.10,54.47],
 ["S7","Dithmarscher Speicherkoog",8.85,54.10],["S8","Amrum",8.35,54.65],["S9","Borkum",6.70,53.58],
 ["S10","Spiekeroog",7.72,53.77],["S11","Norderney",7.15,53.71],["S12","Sylt Süd",8.28,54.78],
 ["S13","Skagen",10.59,57.72],["S14","Nigehörn",8.38,53.94],["S15","Darß",12.50,54.45],
 ["S16","Kap Arkona",13.43,54.68],["S17","Hiddensee",13.10,54.55],["S18","Kieler Ort",10.18,54.37],
 ["S19","Markgrafenheide",12.15,54.20],["S20","Saaremaa",22.05,58.25],["S21","St. Peter-Böhl",8.60,54.29],
 ["S22","Usedom",14.10,53.95],["S23","Bottsand",10.38,54.43],["S25","Trischen",8.68,54.05],
 ["S26","Husum",9.05,54.48],["S32","Alfsee",7.98,52.50]
];
const HUES = [0,200,48,280,125,330,175,25,235,90,305,150,258];   // ganzer Farbkreis, wie überall im Programm
const DEMO = { S4:{up:2.4,gb:30}, S5:{up:1.1,gb:40}, S7:{up:3.0,gb:4}, S10:{up:0,gb:0.5} };

// opts: {lang:"de"|"en", demo:bool, eigene:["S7"], rng:function (nur Test)}
function start(cv, opts){
  opts = opts || {};
  const EN = opts.lang === "en";
  const TR = (de, en) => EN ? en : de;
  const nf = (x, d) => x.toLocaleString(EN ? "en-GB" : "de-DE", {maximumFractionDigits: d});
  const rnd = opts.rng || Math.random;
  const ctx = cv.getContext("2d");
  const DEMOMODE = !!opts.demo;
  const SENDER = !!opts.sender;
  let RV = SENDER ? 0 : 1, GA = RV, ownT = -1e9;   // Einblenden von Stationen/Strömen/Datenbank (Sender: erst mit eigenem Upload)
  const oth = s => SENDER && !eigene.has(s.c) ? 0.6 : 1;   // Sender: fremde Stationen etwas blasser
  // bis zur ersten Antwort nichts behaupten (Beispielwerte nur in der Vorschau)
  const RECV = {name:TR("CoBiS-Datenbank","CoBiS database"), ort:"Freiburg", mb:DEMOMODE?6.5:0, mbAnim:DEMOMODE?6.5:0, on:DEMOMODE, known:DEMOMODE, acc:0};
  let staleAt = "";   // Sender: abgelegter Stand ist alt („Stand von …“)
  let eigene = new Set(opts.eigene || []);
  let quota = 1e12;
  let W=0,H=0,DPR=1;

  // Anordnung (11.12.2026 mit Jonas): ein Rahmen um alles, die Animation bleibt darin; links die
  // Stationen als Punkte (ohne Karte, flächig nach ihrer Lage: Westen links, Norden oben), in der Mitte
  // die CoBiS-Cloud, rechts die CoBiS-Datenbank. Keine Namen an den Punkten: die hochladenden Stationen
  // stehen unten in einer Zeile (Farbpunkt, Name, Tempo).
  const frameTile=()=>({x:10, y:10, w:W-20, h:H-20});
  const LEGH=34;   // Höhe der Namenszeile unten
  const LAY=new Map();
  const CW=()=>W, CX0=()=>0;   // volle Fensterbreite (11.12. mit Jonas)
  // opts.lay (Sender als Seitenhintergrund): Kugel-Höhe/-Größe, Stationsbereich und Datenbank-Höhe vorgeben
  const LY=opts.lay||{};
  const CLX=()=>CX0()+CW()*0.5,   // Kugel genau in der Mitte (alle Rollen)
    CLY=()=>LY.cloudY ? LY.cloudY() : (H-LEGH)*0.47,
    RS=()=>Math.min(CW()<900 ? CW()*0.095 : CW()*0.115, (H-LEGH)*0.23, (typeof LY.cloudR==="function" ? LY.cloudR() : LY.cloudR)||1e9);   // Mitte und Halbmesser der Kugel
  function layoutStations(dt){
    const fr=frameTile(), top=fr.y+((typeof LY.top==="function" ? LY.top() : LY.top)||0)+30, bot=fr.y+fr.h-LEGH-18, x1=Math.max(fr.x+60, Math.min(CLX()-RS()*1.45-24, LY.stX1 ? LY.stX1() : 1e9)),   // schmale Fenster: Stationen nicht in die Kugel
      x0=fr.x+40;   // nicht breiter als 1,3 × Höhe: kein Verzerren in breiten Fenstern
    const list=ST.filter(s=>!s.nopos);
    const LONW=6.3, LONE=15.0, LATN=58.3, LATS=52.4;   // Saaremaa (22° O) liegt am rechten Rand
    const it=list.map(s=>{ const act=(s.on&&s.up>0)||eigene.has(s.c);
      const tx=x0+(Math.min(LONE,Math.max(LONW,s.lon))-LONW)/(LONE-LONW)*(x1-x0) + (s.lon>LONE?Math.min(30,(s.lon-LONE)*4):0);
      const ty=top+(LATN-Math.min(LATN,Math.max(LATS,s.lat)))/(LATN-LATS)*(bot-top);
      let P=LAY.get(s.c); if(!P){ P={x:tx,y:ty,px:tx,py:ty,d:1}; LAY.set(s.c,P); }
      return {s,act,tx,ty,P}; });
    // hochladende Punkte halten etwas Abstand (sonst verschwinden Nachbarn wie Amrum/Sylt ineinander)
    const R=11;
    for(const q of it){ q.P.px+=(q.tx-q.P.px)*0.08; q.P.py+=(q.ty-q.P.py)*0.08; }
    for(let r=0;r<12;r++){
      for(let i=0;i<it.length;i++) for(let j=i+1;j<it.length;j++){ const A=it[i], B=it[j];
        if(!A.act && !B.act) continue;
        const dx=B.P.px-A.P.px, dy=B.P.py-A.P.py, d=Math.hypot(dx,dy)||0.01, m=(A.act&&B.act?R:R*0.6);
        if(d>=m) continue;
        const push=(m-d)/2, ux=dx/d, uy=dy/d, wa=A.act&&B.act?0.5:(A.act?0.25:0.75);
        A.P.px-=ux*push*2*wa; A.P.py-=uy*push*2*wa; B.P.px+=ux*push*2*(1-wa); B.P.py+=uy*push*2*(1-wa); }
      for(const q of it){ q.P.px=Math.max(fr.x+16,Math.min(x1+30,q.P.px)); q.P.py=Math.max(top,Math.min(bot,q.P.py)); } }
    const k=Math.min(1,dt*3);
    for(const q of it){ q.P.x+=(q.P.px-q.P.x)*k; q.P.y+=(q.P.py-q.P.y)*k; q.P.d=0.75+0.25*(q.P.y-top)/Math.max(1,bot-top); }   // oben (fern) etwas kleiner
  }
  const posOf=s=>{ const L=LAY.get(s.c); return L ? [L.x,L.y] : [frameTile().x+40, H/2]; };
  function resize(){
    const r=cv.getBoundingClientRect(); W=Math.max(1,r.width); H=Math.max(1,r.height);
    DPR=Math.min(Q.dpr,devicePixelRatio||1);
    cv.width=Math.round(W*DPR); cv.height=Math.round(H*DPR); ctx.setTransform(DPR,0,0,DPR,0,0);
    ctx.fillStyle="#040a16"; ctx.fillRect(0,0,W,H);
    LAY.clear();   // Stationen sofort an die neue Größe setzen statt hinterherzugleiten
  }
  // Leistung: Stufe 0 = volle Auflösung; 1 = Auflösung ≤ 1,25; 2 = zusätzlich 30 Bilder/s; 3 = Auflösung 1
  const Q={lvl:0, dpr:2, fps:60};
  function setLevel(l){ Q.lvl=l; Q.dpr=[2,1.25,1.25,1,1][l]; Q.fps=l>=4?15:l>=2?30:60; resize(); }   // Stufe 4: 15 Bilder/s, nur wenn Stufe 3 noch zu langsam
  // nächste Stufe, die wirklich etwas ändert (bei Bildschirm-Skalierung ≤ 1,25 bringt die Auflösung nichts)
  function nextLevel(l){ const dev=devicePixelRatio||1;
    for(let n=l+1;n<=4;n++){ const dpr=[2,1.25,1.25,1,1][n], fps=n>=4?15:n>=2?30:60;
      if (fps!==Q.fps || Math.min(dpr,dev)!==Math.min(Q.dpr,dev)) return n; }
    return l; }

  // ---- Stationen ----
  const ST = STATIONS.map(([c,n,lon,lat],i)=>{ const d=DEMOMODE?(DEMO[c]||{up:0,gb:0}):{up:0,gb:0}; return {c,n,lon,lat,h:HUES[i%HUES.length],up:d.up,gb:d.gb,tgt:d.gb,on:true,acc:0}; });
  const stByCode=c=>ST.find(s=>s.c===c);
  function extraStation(c){   // unbekannte Station: zählt in der Cloud mit, hat aber keinen Ort
    const i=Math.abs(parseInt(String(c).slice(1))||0)+7, s={c,n:"",lon:null,lat:null,h:HUES[i%HUES.length],up:0,gb:0,tgt:0,on:true,acc:0,nopos:true};
    ST.push(s); return s; }
  let mouse=null;
  const onMove=e=>{ const r=cv.getBoundingClientRect(); mouse=[e.clientX-r.left,e.clientY-r.top]; }, onLeave=()=>mouse=null;
  cv.addEventListener("mousemove",onMove); cv.addEventListener("mouseleave",onLeave);

  // ---- Cloud: Plasma-Sonne als runde Kugel ----
  const mix=()=>{ const tot=ST.reduce((a,s)=>a+s.gb,0)||1, m=new Map(); for(const s of ST) if(s.gb>0) m.set(s.h,(m.get(s.h)||0)+s.gb/tot); return m.size?[...m]:[[200,1]]; };   // je Farbe einmal (zwei Stationen können eine Farbe teilen)
  const pick=m=>{ let r=rnd(); for(const [h,w] of m){ if((r-=w)<=0) return h; } return m[0][0]; };
  let M=mix();
  const PL=[], NPL=600;
  function spawn(h, a, r){ return {a: a??rnd()*6.283, r: r??Math.sqrt(rnd())*0.95, life:0,
    max:2+rnd()*5, sz:0.07+rnd()*0.18, h:h??pick(M), seed:rnd()*100}; }
  for(let i=0;i<NPL;i++){ const p=spawn(); p.life=rnd()*p.max; PL.push(p); }
  const DP=[];
  const newDP=(h,ph,el,r)=>({h, ph, el, r, tr:0.35+Math.cbrt(rnd())*0.62, v:0.45+rnd()*0.5, z:rnd()*9, sz:0.6+Math.pow(rnd(),2)*1.3,
    tel:Math.asin(rnd()*2-1)});
  const rndDP=h=>{ const u=rnd()*2-1; return newDP(h, rnd()*6.283, Math.asin(u), Math.cbrt(rnd())*0.95); };
  for(let i=0;i<1400;i++) DP.push(rndDP(pick(M)));
  const TILT=0.38;
  const FX=[];
  let FLASH=0, HOV=0, DBPULSE=0;
  const DBP=[];
  let T=0;
  const defm=a=>1+0.035*Math.sin(2*a+T*0.55)+0.025*Math.sin(3*a-T*0.8+1.3)+0.015*Math.sin(5*a+T*1.25+0.4);
  function dpFromScreen(h, dx, dy, rs, r){
    const x=dx/(r*rs), y2=-dy/(r*rs), z2=Math.sqrt(Math.max(0,1-x*x-y2*y2));
    const y=y2*Math.cos(TILT)+z2*Math.sin(TILT), z=-y2*Math.sin(TILT)+z2*Math.cos(TILT);
    const d=newDP(h, Math.atan2(z,x), Math.asin(Math.max(-1,Math.min(1,y))), r); d.fin=0.35; return d; }
  function dpPos(d, c0, rs){
    const ce=Math.cos(d.el), x=ce*Math.cos(d.ph), y=Math.sin(d.el), z=ce*Math.sin(d.ph);
    const y2=y*Math.cos(TILT)-z*Math.sin(TILT), z2=y*Math.sin(TILT)+z*Math.cos(TILT);
    const wob=1+0.04*Math.sin(T*1.7+d.ph*3+d.z);
    const k=defm(Math.atan2(-y2,x));
    return [c0[0]+x*d.r*rs*wob*k, c0[1]-y2*d.r*rs*wob*k, z2]; }
  const SPR=new Map();
  function sprite(h){ if(SPR.has(h)) return SPR.get(h); const c=document.createElement("canvas"); c.width=c.height=64;
    const g=c.getContext("2d"), gr=g.createRadialGradient(32,32,0,32,32,32);
    gr.addColorStop(0,`hsla(${h},100%,70%,1)`); gr.addColorStop(0.35,`hsla(${h},100%,55%,0.45)`); gr.addColorStop(1,`hsla(${h},100%,45%,0)`);
    g.fillStyle=gr; g.fillRect(0,0,64,64); SPR.set(h,c); return c; }
  const HSL=new Map();   // Farbtexte zwischenspeichern (Deckkraft kommt über globalAlpha)
  const hsl=(h,l)=>{ const k=h*1000+l; let s=HSL.get(k); if(!s){ s=`hsl(${h},100%,${l}%)`; HSL.set(k,s); } return s; };
  // Punkte der Kugel gesammelt über WebGL zeichnen (ab 0.9.27) – sieht gleich aus, kostet bei voller
  // Cloud nur einen Bruchteil. Ohne WebGL (oder nur per Software) werden sie wie bisher einzeln gezeichnet.
  const mkPG=()=>{ try{
    const c=document.createElement("canvas"), gl=c.getContext("webgl",{alpha:true,premultipliedAlpha:true,antialias:false,depth:false,stencil:false,failIfMajorPerformanceCaveat:true});
    if(!gl) return null;
    const sh=(t,s)=>{ const o=gl.createShader(t); gl.shaderSource(o,s); gl.compileShader(o); return o; };
    const p=gl.createProgram();
    gl.attachShader(p,sh(gl.VERTEX_SHADER,"attribute vec4 a;attribute vec3 b;uniform vec2 s;varying vec4 c;varying float r;void main(){r=a.z;c=vec4(b*a.w,a.w);gl_Position=vec4(a.x/s.x*2.-1.,1.-a.y/s.y*2.,0.,1.);gl_PointSize=ceil(a.z*2.)+3.;}"));
    gl.attachShader(p,sh(gl.FRAGMENT_SHADER,"precision mediump float;varying vec4 c;varying float r;void main(){float n=ceil(r*2.)+3.;float d=length((gl_PointCoord-.5)*n);gl_FragColor=c*clamp(r+.5-d,0.,1.);}"));
    gl.linkProgram(p); if(!gl.getProgramParameter(p,gl.LINK_STATUS)) return null;
    gl.useProgram(p); gl.bindBuffer(gl.ARRAY_BUFFER,gl.createBuffer());
    const la=gl.getAttribLocation(p,"a"), lb=gl.getAttribLocation(p,"b"); gl.enableVertexAttribArray(la); gl.enableVertexAttribArray(lb);
    gl.vertexAttribPointer(la,4,gl.FLOAT,false,28,0); gl.vertexAttribPointer(lb,3,gl.FLOAT,false,28,16);
    gl.enable(gl.BLEND); gl.blendFunc(gl.ONE,gl.ONE);   // Punkte addieren sich wie bei „lighter“
    return {c,gl,us:gl.getUniformLocation(p,"s"),a:new Float32Array(7*4096),n:0};
  }catch(e){ return null; } };
  let PG=mkPG(), pgLost=0;
  const RGB=new Map();   // hsl(h,100%,l%) als Rot/Grün/Blau 0…1
  function rgb(h,l){ const k=h*1000+l; let v=RGB.get(k); if(!v){ const L=l/100, A=Math.min(L,1-L), f=n=>{ const q=(n+h/30)%12; return L-A*Math.max(-1,Math.min(q-3,9-q,1)); }; v=[f(0),f(8),f(4)]; RGB.set(k,v); } return v; }
  const FL=[];
  // ausgehende Daten zur CoBiS-Datenbank ruhiger (11.12. mit Jonas); etwas weniger Pakete, damit es
  // bei langsameren Paketen nicht dichter wird. Eingehende behalten ihr Tempo.
  const SPEED=0.6, RATE=0.8;
  // Fäden von der Kugel zur Datenbank (wie die der Stationen zur Kugel); die Pakete laufen darauf
  // sie beginnen überall in der Kugel (rundum verteilt, innen wie außen) und sind verschieden gebogen
  const NDT=8, DTH=Array.from({length:NDT},(_,i)=>({ang:(i+rnd()*0.8)/NDT*6.283, rr:0.2+Math.sqrt(rnd())*0.72, sp:(rnd()-.5)*0.12,
    bend:0, wph:rnd()*6.283, wsp:0.3+rnd()*0.4}));
  // Biegungen gleichmäßig verteilt von leicht nach oben über fast gerade bis leicht nach unten (nicht nur zwei Bögen)
  { const bs=DTH.map((_,i)=>-0.32+0.64*(i+0.2+rnd()*0.6)/NDT); for(let i=bs.length-1;i>0;i--){ const j=Math.floor(rnd()*(i+1)); [bs[i],bs[j]]=[bs[j],bs[i]]; }
    DTH.forEach((t,i)=>t.bend=bs[i]); }
  const dthStart=(th,c0,rs)=>{ const k=defm(-th.ang); return [c0[0]+Math.cos(th.ang)*rs*th.rr*k, c0[1]+Math.sin(th.ang)*rs*th.rr*k]; };
  const legHit=[]; let legHover=null;   // Namenszeile: Trefferflächen, Name unter der Maus
  // Kontrollpunkt der Bögen bleibt im Rahmen – so biegen sich die Ströme am Rand entlang statt hinaus
  const ctrl=(a,c,bend)=>{ const mx=(a[0]+c[0])/2, my=(a[1]+c[1])/2, dx=c[0]-a[0], dy=c[1]-a[1];
    return [Math.max(30,Math.min(W-30, mx - dy*bend)), Math.max(40,Math.min(H-LEGH-24, my + dx*bend - Math.hypot(dx,dy)*0.08))]; };
  const bendOf=th=>th.bend + 0.12*Math.sin(T*th.wsp*0.5 + th.wph) + 0.04*Math.sin(T*th.wsp*1.1 + th.wph*1.7);   // ruhiger (11.12.)
  const qb=(a,b,c,t)=>{ const u=1-t; return [u*u*a[0]+2*u*t*b[0]+t*t*c[0], u*u*a[1]+2*u*t*b[1]+t*t*c[1]]; };

  // Safari bis 17 kennt ctx.filter nicht: dann Schein wie in der Vorschau per shadowBlur je Strich
  const HAS_FILTER = (()=>{ try { const t=document.createElement("canvas").getContext("2d"); if(typeof t.filter!=="string") return false; t.filter="blur(1px)"; return t.filter==="blur(1px)"; } catch(e){ return false; } })();
  // ---- Leuchtebene der Ströme (statt shadowBlur je Strich) ----
  const GL=document.createElement("canvas"), glx=GL.getContext("2d");
  const GB=document.createElement("canvas"), gbx=GB.getContext("2d");
  const GS=0.5;   // halbe Auflösung reicht für den weichen Schein
  function glowBegin(){ const w=Math.max(1,Math.round(cv.width*GS)), h=Math.max(1,Math.round(cv.height*GS));
    if(GL.width!==w||GL.height!==h){ GL.width=GB.width=w; GL.height=GB.height=h; }
    glx.setTransform(1,0,0,1,0,0); glx.globalCompositeOperation="source-over"; glx.clearRect(0,0,w,h);
    glx.setTransform(DPR*GS,0,0,DPR*GS,0,0); glx.globalCompositeOperation="lighter"; glx.lineCap="round"; }
  function glowEnd(){
    // shadowBlur 9 = Gauß mit σ 4,5 Gerätepixeln → in der halben Auflösung σ 2,25
    gbx.setTransform(1,0,0,1,0,0); gbx.globalCompositeOperation="source-over"; gbx.clearRect(0,0,GB.width,GB.height);
    gbx.filter="blur("+(4.5*GS)+"px)"; gbx.drawImage(GL,0,0); gbx.filter="none";
    ctx.save(); ctx.setTransform(1,0,0,1,0,0); ctx.globalCompositeOperation="lighter"; ctx.imageSmoothingEnabled=true;
    ctx.drawImage(GB,0,0,cv.width,cv.height); ctx.restore(); }

  // ---- Daten von außen ----
  // k: Antwort von /api/cloudmap
  // Tempo für die Animation: bis ~2 MB/s wie bisher, darüber stark gedämpft (12 MB/s ≈ 4,5)
  let cntAt=0, lastZ="";
  function upEff(mb){ return mb<=2 ? mb : 2+1.4*Math.log2(1+(mb-2)/4); }
  function update(k){
    if(!k) return;
    if (k.eigene) eigene=new Set(k.eigene);
    staleAt=""; if (k.alt && k.zeit){ const d=new Date(k.zeit); if(!isNaN(d)) staleAt=d.toLocaleString(EN?"en-GB":"de-DE",{day:"2-digit",month:"2-digit",hour:"2-digit",minute:"2-digit"}); }
    if (k.quota>0) quota=k.quota;
    const seen=new Set();
    // neue Cloud-Zählung (alle 5 min)? Dann ALLE Stationen übernehmen (der Download-Abzug wird
    // anteilig geschätzt und muss korrigiert werden); dazwischen weiter hochrechnen.
    // Neue Zählung erkennbar am Zeitstempel (ab 0.9.26): solange er gleich bleibt, wird nicht
    // auf den alten Wert zurückgesetzt (vorher alle 7 min – Sägezahn). Ältere Empfänger: wie bisher.
    const now=Date.now(), fresh=k.zaehlung ? k.zaehlung!==lastZ
      : ((k.stationen||[]).some(x=>{ const c0=String(x.station||""); if(!c0) return false; const s0=stByCode(c0); return !s0 || s0.cnt!==(x.bytes||0); }) || now-cntAt>7*60e3);
    if (k.zaehlung) lastZ=k.zaehlung;
    if (fresh) cntAt=now;
    for(const x of (k.stationen||[])){ const c=String(x.station||""); if(!c) continue; seen.add(c);
      const s=stByCode(c)||extraStation(c); s.unk = x.hoch_mb_s>0 && x.hoch_mb_s<0.002;   // alter Sender: lädt, Tempo unbekannt (Merkwert 0,001)
      s.up = s.unk ? 1.2 : x.hoch_mb_s>0 ? Math.min(x.hoch_mb_s,100) : 0;
      // Cloud-Zählung kommt nur alle 5 min: nur eine NEUE Zählung übernehmen, dazwischen weiter
      // hochrechnen – sonst springt die Anzeige bei jeder Abfrage zurück (22.12.)
      // Sender, eigene Station: Hochrechnung aus dem eigenen Tempo behalten – nur eine wirklich neue
      // Zählung (> 0) übernehmen, nie den 7-min-Rückfall (sonst springt sie beim Hochladen zurück)
      const cnt=(x.bytes||0), own=SENDER&&eigene.has(c);
      if(s.cnt===undefined) s.tgt=cnt/1e9;
      else if(fresh && (!own || !s.up || (cnt>0 && s.cnt!==cnt))) s.tgt=cnt/1e9;   // lädt die eigene Station nicht (mehr), gilt die Zählung
      if(s.cnt===undefined || fresh) s.cnt=cnt;
      if(s.first===undefined){ s.first=true; s.gb=s.tgt; } }
    for(const s of ST) if(!seen.has(s.c)){ s.up=0; s.unk=false; s.tgt=0; s.cnt=0; }
    if (k.ort && k.ort.name) RECV.ort=k.ort.name;
    RECV.on=!!k.laedt; RECV.mb=k.laden_mb_s>0?Math.min(k.laden_mb_s,200):0; RECV.known=RECV.mb>0;
    if(RECV.on && !RECV.mb) RECV.mbAnim=2; else RECV.mbAnim=upEff(RECV.mb); // gedämpft wie beim Upload (ab 0.9.26)
    if(!started){ started=true; M=mix(); }
  }
  let started=DEMOMODE;
  if(DEMOMODE){ RECV.mbAnim=RECV.mb; }

  // ---- Bildschleife ----
  let last=-1, ftAvg=16, slowFor=0, fastFor=0, running=true, raf=0, acc=0, MT=0;
  let inView=true;   // weggescrollt: nicht rechnen (schont schwache Rechner beim Umwandeln)
  const io=window.IntersectionObserver ? new IntersectionObserver(e=>{ inView=e[e.length-1].isIntersecting; }) : null;
  if (io) io.observe(cv);
  function visible(){ return !document.hidden && inView && (LY.bg || cv.offsetParent!==null) && W>2 && H>LEGH+60; }
  function loop(now){
    raf=0; if(!running) return;
    if(!visible()){ last=-1; raf=requestAnimationFrame(loop); return; }
    if(last<0){ last=now; raf=requestAnimationFrame(loop); return; }
    const el=now-last;
    if(Q.fps<60 && el<1000/Q.fps-4){ raf=requestAnimationFrame(loop); return; }   // 30 Bilder/s
    last=now;
    try { frame(Math.min(.07,el/1000), el); }
    catch(e){ if(!loop.warned){ loop.warned=true; console.error("cloudmap:", e); } resize(); }   // nie stehen bleiben; resize setzt den Zeichenzustand (Zuschnitt) zurück
    raf=requestAnimationFrame(loop);
  }
  function adapt(el){
    // gleitende Bildzeit; nur bei dauerhaft langsamem Bild abstufen (Grafik bleibt gleich)
    if (el>250) return;   // Pause/Tabwechsel/Speichern: kein Maß für die Bildrate
    ftAvg=ftAvg*0.95+el*0.05;
    const target=1000/Q.fps;
    if (ftAvg>target*1.6) { slowFor+=el; fastFor=0; } else if (ftAvg<target*1.15) { fastFor+=el; slowFor=0; } else { slowFor=0; fastFor=0; }
    // nur abstufen, nicht wieder hoch (sonst pendelt es und das Bild blitzt bei jedem Wechsel)
    if (slowFor>3000){ const n=nextLevel(Q.lvl); if(n!==Q.lvl){ setLevel(n); ftAvg=1000/Q.fps; } slowFor=0; }
  }

  function frame(dt, el){
    if(el!==undefined && !opts.fixed) adapt(el);
    T+=dt;
    if (DEMOMODE){
      for(const s of ST) if(s.on&&s.up>0) s.gb+=s.up*dt*0.02;
      if (RECV.on){ const tot=ST.reduce((a,s)=>a+s.gb,0)||1;
        for(const s of ST) s.gb=Math.max(0, s.gb - RECV.mb*dt*0.02*s.gb/tot); }
    } else {
      // echte Werte: Hochgeladenes kommt dazu, Heruntergeladenes geht anteilig ab; die Zählung der
      // Cloud (alle 5 min) zieht die Werte sanft nach
      const tot=ST.reduce((a,s)=>a+s.tgt,0)||1;
      for(const s of ST){ if(s.up>0) s.tgt=Math.min(quota>0?quota/1e9:1e6, s.tgt+s.up*dt/1000);
        if(RECV.on && RECV.mb>0) s.tgt=Math.max(0, s.tgt-RECV.mb*dt/1000*s.tgt/tot);
        s.gb+=(s.tgt-s.gb)*Math.min(1,dt*0.5); if(s.gb<1e-4) s.gb=0; }
    }
    if (T-MT>1){ M=mix(); MT=T; }
    ctx.globalCompositeOperation="source-over";
    // Nachleuchten wie in der Vorschau: je Bild 40 % übermalen (auch bei 30 Bildern/s – so bleibt
    // die Helligkeit gleich, nur die Spur wird etwas länger)
    ctx.globalAlpha=1; ctx.fillStyle="rgba(4,10,22,0.40)";
    ctx.fillRect(0,0,W,H);

    layoutStations(dt);
    // Kugel in der Mitte, Datenbank rechts (ohne eigenen Rahmen), ein Rahmen um alles
    const rs=RS();
    // die Kugel schwebt langsam in einem kleinen Bereich hin und her (zwei überlagerte, langsame Schwingungen)
    const cL=[CLX(), CLY()];   // feste Stelle für die Beschriftung
    const c0=[CLX()+rs*(0.10*Math.sin(T*0.21)+0.04*Math.sin(T*0.47+1.3)), CLY()+rs*(0.07*Math.sin(T*0.17+0.8)+0.03*Math.sin(T*0.39+2.1))];
    const rn=[CX0()+Math.min(CW()*0.875, CW()-105), LY.dbY ? LY.dbY() : CLY()], on=RECV.on;   // Datenbank mittig rechts, auf Höhe der Kugelmitte
    { const fr=frameTile(); ctx.globalAlpha=1; ctx.strokeStyle="rgba(120,170,255,0.30)"; ctx.lineWidth=1;
      if (!opts.noframe){ ctx.beginPath(); if(ctx.roundRect) ctx.roundRect(fr.x,fr.y,fr.w,fr.h,12); else ctx.rect(fr.x,fr.y,fr.w,fr.h); ctx.stroke(); }   // Sender: ohne Rahmen
      ctx.save(); ctx.beginPath(); if(ctx.roundRect) ctx.roundRect(fr.x+1,fr.y+1,fr.w-2,fr.h-2,11); else ctx.rect(fr.x+1,fr.y+1,fr.w-2,fr.h-2); ctx.clip(); }   // nichts über den Rahmen hinaus
    ctx.globalCompositeOperation="lighter";
    { const g0=[c0[0], c0[1]+rs*1.5], rx=rs*1.4, ry=rx*0.35;
      const g=ctx.createRadialGradient(g0[0],g0[1],0,g0[0],g0[1],rx);
      g.addColorStop(0,`hsla(${M[0][0]},100%,55%,0.16)`); g.addColorStop(1,"rgba(0,0,0,0)");
      ctx.fillStyle=g; ctx.save(); ctx.translate(g0[0],g0[1]); ctx.scale(1,ry/rx); ctx.beginPath(); ctx.arc(0,0,rx,0,6.283); ctx.fill(); ctx.restore(); }

    // Sender: solange die eigene Station nicht hochlädt, nur die Cloud; Stationen, Ströme und Datenbank
    // blenden erst mit dem eigenen Upload weich ein. Andere Stationen dort etwas blasser.
    { const ownAct=[...eigene].some(c=>{ const s=stByCode(c); return s && s.on && s.up>0; });
      if (ownAct) ownT=T;   // 45 s Nachlauf: kurze Pausen blenden nicht aus
      const tg = !SENDER || T-ownT<45 ? 1 : 0; RV += (tg-RV)*Math.min(1,dt*1.5); if(Math.abs(tg-RV)<0.002) RV=tg; GA=RV; }
    for(const s of ST){ if(s.nopos||!s.on||!s.up) continue; if(SENDER && RV<0.3){ s.acc=0; continue; }
      const ue=upEff(s.up);   // schnelle Leitungen gedämpft (22.12.: 12 MB/s war viel zu hektisch)
      s.acc=Math.min(40,s.acc+dt*ue*1.6);   // deutlich weniger Striche (11.12.)
      while(s.acc>=1){ s.acc-=1;
        if(!s.th) s.th=Array.from({length:7},()=>({ang:rnd()*6.283, rr:0.35+Math.sqrt(rnd())*0.6, sp:(rnd()-.5)*0.25, bend:(rnd()-.5)*0.7, wph:rnd()*6.283, wsp:0.35+rnd()*0.5}));
        const th=s.th[Math.floor(rnd()*s.th.length)];
        const f={k:"up", st:s, da:0, th, bo:0,   /* genau auf dem Faden */ t:0, v:(0.10+Math.min(ue,3)*0.09)*(0.65+rnd()*0.7), h:s.h, mb:s.up};   // Fluggeschwindigkeit gedeckelt, mehr Tempo = mehr Striche
        if (FL.length < (Q.lvl>=2 ? 900 : 2500)) FL.push(f); } }   // Notbremse bei extrem vielen Strömen
    if (on && GA>0.3){ RECV.acc=Math.min(20,(RECV.acc||0)+dt*RECV.mbAnim*1.0*RATE);
      while(RECV.acc>=1 && DP.length){ RECV.acc-=1;
        // erst den Faden wählen, dann einen Punkt in der Nähe seines Anfangs (überall in der Kugel)
        const th=DTH[Math.floor(rnd()*NDT)], st0=dthStart(th,c0,rs); let bi=-1, bs=-1e9, bp=null;
        for(let n=0;n<30;n++){ const i=Math.floor(rnd()*DP.length), q=dpPos(DP[i],c0,rs);   // Punkt möglichst nah am Fadenanfang
          const sc=-Math.hypot(q[0]-st0[0],q[1]-st0[1]); if(sc>bs){bs=sc;bi=i;bp=q;} }
        if (bi<0){ bi=0; bp=dpPos(DP[0],c0,rs); }
        const d=DP.splice(bi,1)[0];
        // der Punkt leuchtet an seiner Stelle kurz auf und zieht sich dann zum Strahl (pre: 0 → 1)
        const fr0=(bp[2]+1)/2, r0=(0.7+fr0*2.0)*d.sz;
        FL.push({k:"down", dx:(bp[0]-c0[0])/rs, dy:(bp[1]-c0[1])/rs, t:0, pre:0, r0, fr0, th, bo:0, v:SPEED*(0.10+Math.min(RECV.mbAnim,3)*0.05)*(0.65+rnd()*0.7), h:d.h, mb:RECV.mbAnim}); } }
    for(const s of ST){ if(s.nopos||!s.on||!s.up||!s.th) continue; const p0=posOf(s); ctx.globalAlpha=GA*oth(s);
      for(const th of s.th){ th.ang+=dt*th.sp*0.1;
        const k=defm(-th.ang), c=[c0[0]+Math.cos(th.ang)*rs*th.rr*k, c0[1]+Math.sin(th.ang)*rs*th.rr*k], a=[p0[0],p0[1]];
        const b=ctrl(a,c,bendOf(th));
        const g=ctx.createLinearGradient(a[0],a[1],c[0],c[1]);
        g.addColorStop(0,`hsla(${s.h},100%,60%,${0.05+0.03*Math.min(3,s.up)})`); g.addColorStop(0.6,`hsla(${s.h},100%,65%,${0.10+0.04*Math.min(3,s.up)})`); g.addColorStop(0.82,`hsla(${s.h},100%,68%,${0.03+0.01*Math.min(3,s.up)})`); g.addColorStop(1,`hsla(${s.h},100%,70%,0)`);   // in der Kugel nur noch zart
        ctx.strokeStyle=g; ctx.lineWidth=0.8; ctx.beginPath(); ctx.moveTo(a[0],a[1]);
        ctx.quadraticCurveTo(b[0],b[1],c[0],c[1]); ctx.stroke(); } }
    // Fäden zur CoBiS-Datenbank (nur solange heruntergeladen wird), türkis wie die Datenbank
    ctx.globalAlpha=GA;
    if (on){
      for(const th of DTH){ th.ang+=dt*th.sp*0.1; const a=dthStart(th,c0,rs), c=[rn[0],rn[1]];
        const b=ctrl(a,c,bendOf(th)), g=ctx.createLinearGradient(a[0],a[1],c[0],c[1]);
        g.addColorStop(0,"hsla(170,100%,70%,0)"); g.addColorStop(0.25,"hsla(170,100%,65%,0.03)"); g.addColorStop(0.45,"hsla(170,100%,65%,0.10)"); g.addColorStop(1,"hsla(165,100%,60%,0.16)");
        ctx.strokeStyle=g; ctx.lineWidth=0.8; ctx.beginPath(); ctx.moveTo(a[0],a[1]); ctx.quadraticCurveTo(b[0],b[1],c[0],c[1]); ctx.stroke(); } }
    // Ströme: Strich hier, Leuchtschein gesammelt in der Leuchtebene
    const glow=FL.length>0 && HAS_FILTER; if(glow) glowBegin();
    ctx.lineWidth=1.3; ctx.lineCap="round"; glx.lineWidth=1.3;
    if(!HAS_FILTER){ ctx.shadowBlur = FL.length>400 ? 0 : 9; }
    let ga=GA;
    for(let i=FL.length-1;i>=0;i--){ const f=FL[i]; ga=GA*(f.st?oth(f.st):1);
      if (f.pre!==undefined && f.pre<1){   // Aufleuchten an der Stelle in der Kugel, Punkt wird etwas größer und heller
        f.pre=Math.min(1,f.pre+dt*3.2); const e=f.pre*f.pre, rr=f.r0*(1+0.7*e), fa=Math.min(1,(0.08+0.38*f.fr0*f.fr0)+0.6*e);
        if(!HAS_FILTER){ ctx.shadowColor=hsl(f.h,55); ctx.shadowBlur=9*e; }
        ctx.globalAlpha=ga*(fa); ctx.fillStyle=hsl(f.h,Math.round(48+f.fr0*14+e*14)); ctx.beginPath(); const [px,py]=dthStart(f.th,c0,rs); ctx.arc(px,py,rr,0,6.283); ctx.fill();   // Aufleuchten am Fadenanfang
        if(!HAS_FILTER) ctx.shadowBlur = FL.length>400 ? 0 : 9;
        if(glow){ glx.globalAlpha=ga*(0.5*e); glx.fillStyle=hsl(f.h,55); glx.beginPath(); glx.arc(px,py,rr*1.4,0,6.283); glx.fill(); }
        continue; }
      let a,c; const fa=f.k==="up" ? f.th.ang+f.da : 0;   // Ziel folgt dem Faden, auch wenn er sich bewegt
      const rim=f.k==="up" ? [c0[0]+Math.cos(fa)*rs*f.th.rr*defm(-fa), c0[1]+Math.sin(fa)*rs*f.th.rr*defm(-fa)] : null;
      if (f.k==="up"){ a=posOf(f.st); c=rim; } else { a=dthStart(f.th,c0,rs); c=[rn[0],rn[1]]; }   // Pakete laufen genau auf dem Faden zur Datenbank
      const b=ctrl(a,c,f.th ? bendOf(f.th)+f.bo : 0.12);
      // Tempo und Strichlänge in Bildpunkten, nicht als Anteil des Wegs: weit entfernte Stationen
      // bekommen keine längeren, schnelleren Striche (Bezugsweg L0 = 3 Kugelhalbmesser)
      const LK=(rs*3)/Math.max(rs, Math.hypot(b[0]-a[0],b[1]-a[1])+Math.hypot(c[0]-b[0],c[1]-b[1]));
      f.t+=dt*f.v*LK;
      if (f.t>=1){ FL.splice(i,1);
        if (f.k==="up"){ if (ga>0.15){   // unsichtbar angekommen (Sender blendet gerade aus): kein Aufleuchten
          { const nd=dpFromScreen(f.h, (c[0]-c0[0])/defm(-fa), (c[1]-c0[1])/defm(-fa), rs, 0.97);
            nd.fin=1; nd.post=1; nd.arr=1; DP.push(nd); }
          FLASH=Math.min(0.6, FLASH+0.05);
          const j=Math.floor(rnd()*PL.length); PL[j]=spawn(f.h, fa, 0.92); } }
        else { DBP.push({h:f.h, a:rnd()*6.283, r:16+rnd()*10, t:0}); DBPULSE=Math.min(1,DBPULSE+0.15); }
        continue; }
      const al = f.k==="up" ? Math.min(1,f.t*8/LK) : Math.min(1,(1-f.t)*6/LK);   // ab: kein Einblenden, kommt aus dem Punkt
      const ln=(0.02+Math.min(0.05,f.mb*0.008))*LK, endK = f.k==="up" ? Math.min(1,(1-f.t)/(0.18*LK)) : Math.min(1,f.t/(0.18*LK));
      const p=qb(a,b,c,f.t), r=qb(a,b,c,Math.max(0,f.t-ln*endK));
      if(!HAS_FILTER) ctx.shadowColor=hsl(f.h,55);
      ctx.globalAlpha=ga*(0.62*al); ctx.strokeStyle=hsl(f.h,60);   // weniger strahlend, die Cloud sticht heraus
      ctx.beginPath(); ctx.moveTo(r[0],r[1]); ctx.lineTo(p[0],p[1]); ctx.stroke();
      if(glow){ glx.globalAlpha=ga*(0.45*al); glx.strokeStyle=hsl(f.h,55);
        glx.beginPath(); glx.moveTo(r[0],r[1]); glx.lineTo(p[0],p[1]); glx.stroke(); }
      if (endK<1){ const fa=(1-endK)*al, rr=f.k==="down"&&f.r0 ? Math.max(1,f.r0*1.7)*(1-endK)+1*endK : 1+1.6*(1-endK);
        ctx.globalAlpha=ga*(0.7*fa); ctx.fillStyle=hsl(f.h,66); ctx.beginPath(); ctx.arc(p[0],p[1],rr,0,6.283); ctx.fill();
        if(glow){ glx.globalAlpha=ga*(0.5*fa); glx.fillStyle=hsl(f.h,55); glx.beginPath(); glx.arc(p[0],p[1],rr,0,6.283); glx.fill(); } } }
    ctx.globalAlpha=1; ctx.shadowBlur=0;
    if(glow){ glx.globalAlpha=1; glowEnd(); }

    FLASH=Math.max(0,FLASH-dt*0.5);
    HOV += ((mouse && Math.hypot(mouse[0]-c0[0], mouse[1]-c0[1]) < rs*1.15 ? 1 : 0) - HOV)*Math.min(1,dt*4);
    if (HOV>0.01){ const hg=ctx.createRadialGradient(c0[0],c0[1],rs*0.3,c0[0],c0[1],rs*1.45);
      hg.addColorStop(0,`hsla(${M[0][0]},100%,70%,${0.13*HOV})`); hg.addColorStop(0.7,`hsla(${M[0][0]},100%,60%,${0.08*HOV})`); hg.addColorStop(1,"rgba(0,0,0,0)");
      ctx.fillStyle=hg; ctx.beginPath(); ctx.arc(c0[0],c0[1],rs*1.45,0,6.283); ctx.fill(); }
    const halo=ctx.createRadialGradient(c0[0],c0[1],rs*0.2,c0[0],c0[1],rs*1.7);
    halo.addColorStop(0,`hsla(${M[0][0]},100%,${45+FLASH*30+HOV*8}%,${0.10+FLASH*0.35+HOV*0.06})`); halo.addColorStop(1,"rgba(0,0,0,0)");
    ctx.fillStyle=halo; ctx.beginPath(); ctx.arc(c0[0],c0[1],rs*1.7,0,6.283); ctx.fill();
    for(let i=0;i<PL.length;i++){ const p=PL[i];
      p.life+=dt; if(p.life>p.max){ PL[i]=spawn(); continue; }
      const w = 0.55*(1.25-p.r) + 0.9*Math.sin(3*p.a + T*0.45 + p.seed) * 0.35;
      const flare = Math.pow(Math.max(0, Math.sin(2*p.a + T*0.28 + 0.7*Math.sin(T*0.13))), 4)*0.55;
      const vr = 0.22*Math.sin(2*p.a - T*0.35 + p.r*7 + p.seed*0.3) + 0.08*Math.cos(5*p.a + T*0.8) + (p.r>0.75 ? flare : 0);
      p.a += dt*(w + (p.r>1 ? 0.35*Math.sin(T*0.9+p.seed) : 0)); p.r = Math.min(1.6, Math.max(0.03, p.r + dt*vr*0.6));
      if (p.r>1.3) p.life += dt*2.5;
      const f = Math.sin(Math.PI*p.life/p.max);
      const k=defm(-p.a), x=c0[0]+Math.cos(p.a)*p.r*rs*k, y=c0[1]+Math.sin(p.a)*p.r*rs*k;
      if (HOV>0.01 && mouse){ const dd=Math.hypot(x-mouse[0],y-mouse[1]); if(dd<rs*0.45) p.a+=dt*0.6*HOV*(1-dd/(rs*0.45)); }
      const sz=rs*p.sz*(0.6+0.5*f)*(p.r>1?1.4:1), al=0.05*f*(0.35+0.65*Math.min(1,p.r))*(p.r>1.1?0.8:1);
      ctx.globalAlpha=al; ctx.drawImage(sprite(p.h), x-sz, y-sz, sz*2, sz*2);
    }
    ctx.globalAlpha=1;
    { const pul=0.85+0.15*Math.sin(T*0.8), sz=rs*0.32*pul; ctx.globalAlpha=0.22;
      ctx.drawImage(sprite(M[0][0]), c0[0]-sz, c0[1]-sz, sz*2, sz*2); ctx.globalAlpha=0.10;
      ctx.drawImage(sprite(48), c0[0]-sz*0.45, c0[1]-sz*0.45, sz*0.9, sz*0.9); ctx.globalAlpha=1; }
    { const target=Math.min(3000, Math.round(500+ST.reduce((a,s)=>a+s.gb,0)*18));
      const cnt=new Map(); for(const d of DP) if(!d.die) cnt.set(d.h,(cnt.get(d.h)||0)+1);
      for(const [h,w] of M){ const want=target*w, have=cnt.get(h)||0;
        if (have>want*1.08+3){ let n=Math.min(6,Math.ceil((have-want)*dt*2)); for(let k=0;k<60&&n>0;k++){ const d=DP[Math.floor(rnd()*DP.length)]; if(d.h===h&&!d.die){ d.die=1; n--; } } }   // zufällig, nicht die ältesten
        else if (have<want*0.92-3){ const n=Math.min(6,Math.ceil((want-have)*dt*2)); for(let k=0;k<n;k++){ const d=rndDP(h); d.fin=0; DP.push(d); } } }
      const hs=new Set(M.map(m=>m[0])); for(const d of DP) if(!hs.has(d.h) && !d.die) d.die=1; }
    // Ausschnitt um die Kugel in Gerätepixeln (Punkte bleiben innerhalb von etwa 1,1 × Halbmesser)
    // Grafiktreiber neu gestartet: nach 5 s neu versuchen, höchstens dreimal, bis dahin der alte Weg. Unter 800 Punkten lohnt es nicht.
    if(PG && PG.gl.isContextLost()){ if(!PG.lostT) PG.lostT=T; else if(T-PG.lostT>5 && pgLost<3){ pgLost++; PG=mkPG(); } }
    const glp=!!PG && DP.length>800 && !PG.gl.isContextLost(), gx=Math.floor((c0[0]-rs*1.25-14)*DPR), gy=Math.floor((c0[1]-rs*1.25-14)*DPR), gs=Math.ceil((rs*2.5+28)*DPR);
    if(glp){ PG.n=0; if(PG.a.length<(DP.length*2+16)*7) PG.a=new Float32Array((DP.length*2+1024)*7); }
    for(let i=DP.length-1;i>=0;i--){ const d=DP[i];
      if (d.die){ d.die-=dt*0.6; if(d.die<=0){ DP.splice(i,1); continue; } }
      if (d.fin!==undefined && d.fin<1) d.fin=Math.min(1,d.fin+dt*0.7);
      if (d.post) d.post=Math.max(0,d.post-dt*1.6);
      // angekommener Punkt bleibt nur kurz an der Ankunftsstelle: danach blendet er aus und ein gleicher Punkt
      // blendet an zufälliger Stelle ein – so bleibt die Kugel immer gleichmäßig gefüllt
      if (d.arr && !d.post && !d.die){ d.arr=0; d.die=1; const n=rndDP(d.h); n.fin=0; DP.push(n); }
      d.ph += dt*d.v*(1.35-d.r)*(0.8+0.4*Math.cos(d.el)); d.r += (d.tr-d.r)*Math.min(1,dt*0.25);
      d.el += (d.tel-d.el)*Math.min(1,dt*0.18) + dt*0.08*Math.sin(T*0.5+d.z);
      if (d.el>1.5) d.el=1.5; if (d.el<-1.5) d.el=-1.5;
      let [x,y,z]=dpPos(d,c0,rs), fr=(z+1)/2;
      let near=0;
      // Maus: Punkte an der Stelle zittern unruhig und weichen leicht aus (wie ein schwacher Gegenmagnet)
      // ruhig: Ziel-Versatz wird weich angesteuert (nicht sprunghaft), Zittern langsamer und kleiner
      { let tx=0, ty=0;
        if (HOV>0.01 && mouse){ const dx=x-mouse[0], dy=y-mouse[1], dd=Math.hypot(dx,dy), R=rs*0.45;
          if (dd<R && dd>0.1){ near=(1-dd/R)*HOV; const push=near*near*9;
            tx=dx/dd*push + Math.sin(T*3.1+d.z*17)*near*2.2; ty=dy/dd*push + Math.cos(T*2.7+d.ph*11)*near*2.2; } }
        const kk=Math.min(1,dt*2.5); d.ox=(d.ox||0)+(tx-(d.ox||0))*kk; d.oy=(d.oy||0)+(ty-(d.oy||0))*kk;
        x+=d.ox; y+=d.oy; }
      d.sx=x; d.sy=y; d.sf=fr;
      const fade=(d.fin===undefined?1:d.fin)*(d.die||1);
      const po=d.post ? d.post*d.post : 0;   // gerade angekommen: groß und hell, klingt zum normalen Punkt ab
      const al=Math.min(1,(0.08+0.38*fr*fr)*fade*(1+0.4*HOV)+near*0.05+0.6*po), li=Math.round(42+fr*18+HOV*9+near*4+po*14), rr=(0.7+fr*2.0)*d.sz*(1+near*0.1)*(1+0.7*po);
      if(glp){ const q=rgb(d.h,li), A=PG.a; let o=PG.n++*7; A[o++]=x*DPR-gx; A[o++]=y*DPR-gy; A[o++]=rr*DPR; A[o++]=al; A[o++]=q[0]; A[o++]=q[1]; A[o]=q[2]; }
      else { ctx.globalAlpha=al; ctx.fillStyle=hsl(d.h,li); ctx.beginPath(); ctx.arc(x,y,rr,0,6.283); ctx.fill(); }
      if (po>0.02){ ctx.globalAlpha=0.35*po; ctx.drawImage(sprite(d.h), x-9*po-3, y-9*po-3, 18*po+6, 18*po+6); }
    }
    if(glp && PG.n){ const {c,gl}=PG; if(c.width!==gs) c.width=c.height=gs;
      gl.viewport(0,0,gs,gs); gl.uniform2f(PG.us,gs,gs); gl.clearColor(0,0,0,0); gl.clear(gl.COLOR_BUFFER_BIT);
      gl.bufferData(gl.ARRAY_BUFFER,PG.a.subarray(0,PG.n*7),gl.DYNAMIC_DRAW); gl.drawArrays(gl.POINTS,0,PG.n);
      ctx.globalAlpha=1; ctx.drawImage(c,gx/DPR,gy/DPR,gs/DPR,gs/DPR); }
    ctx.globalAlpha=1;
    ctx.lineWidth=0.6;
    for(let i=0;i<DP.length;i+=3){ const d=DP[i]; if(d.sx===undefined) continue;
      if(d.nb===undefined || !DP[d.nb] || DP[d.nb].h!==d.h){ d.nb=Math.floor(rnd()*DP.length); continue; }
      const e=DP[d.nb]; if(e.sx===undefined) continue;
      const dist=Math.hypot(d.sx-e.sx,d.sy-e.sy); if(dist>rs*0.28 || dist<2) { if(rnd()<0.02) d.nb=undefined; continue; }
      ctx.globalAlpha=0.06*Math.min(d.sf,e.sf)*(1-dist/(rs*0.28));
      ctx.strokeStyle=hsl(d.h,70); ctx.beginPath(); ctx.moveTo(d.sx,d.sy); ctx.lineTo(e.sx,e.sy); ctx.stroke(); }
    ctx.globalAlpha=1;
    for(let i=FX.length-1;i>=0;i--){ const e=FX[i]; e.t+=dt*1.6; if(e.t>=1){FX.splice(i,1);continue}
      const sz=rs*(0.18+0.12*e.t); ctx.globalAlpha=0.35*Math.sin(Math.PI*e.t);
      ctx.drawImage(sprite(e.h), c0[0]+e.dx*rs-sz, c0[1]+e.dy*rs-sz, sz*2, sz*2); }
    ctx.globalAlpha=1;
    if (HOV>0.01 && mouse && Math.hypot(mouse[0]-c0[0], mouse[1]-c0[1]) < rs*1.15){   // ganz leichter Schein an der Mausstelle
      const sz=rs*0.22; ctx.globalAlpha=0.07*HOV; ctx.drawImage(sprite(M[0][0]), mouse[0]-sz, mouse[1]-sz, sz*2, sz*2); ctx.globalAlpha=1; }
    // Stationen: nur Punkte; Name bei Upload oder beim Darüberfahren (im Sender die eigene immer)
    ctx.globalCompositeOperation="source-over";
    let hover=null, best=12;
    legHover=null; if(mouse) for(const r of legHit) if(mouse[0]>=r[0]&&mouse[0]<=r[0]+r[2]&&mouse[1]>=r[1]&&mouse[1]<=r[1]+r[3]) legHover=r[4];
    const pts=ST.filter(s=>!s.nopos).map(s=>({s,p:posOf(s)})).map(({s,p})=>{ if(mouse){ const d=Math.hypot(mouse[0]-p[0],mouse[1]-p[1]); if(d<best){best=d;hover=s;} } return {s,x:p[0],y:p[1]}; });
    for(const o of pts){ const s=o.s, act=s.on&&s.up>0, pul=act?1+0.25*Math.sin(T*4+o.x):1;
      ctx.globalAlpha=GA*(SENDER && !eigene.has(s.c) ? (act?0.75:0.45) : 1);   // Sender: fremde und ruhende Stationen blasser
      ctx.shadowColor=`hsl(${s.h},100%,60%)`; ctx.shadowBlur=act?18:6;
      ctx.fillStyle=act?`hsl(${s.h},100%,62%)`:`hsla(${s.h},70%,58%,0.7)`;
      const dz=(LAY.get(s.c)||{d:1}).d;   // oben (fern) etwas kleiner
      ctx.beginPath(); ctx.arc(o.x,o.y,(act?4.5:2.6)*pul*dz,0,6.283); ctx.fill();
      if (eigene.has(s.c)){ ctx.shadowBlur=0; ctx.lineWidth=1.2; ctx.strokeStyle=`hsla(${s.h},100%,75%,0.9)`;   // eigene Station: Ring
        ctx.beginPath(); ctx.arc(o.x,o.y,9+1.5*Math.sin(T*2),0,6.283); ctx.stroke(); } }
    ctx.shadowBlur=0; ctx.textAlign="left"; ctx.font="12px system-ui,sans-serif"; ctx.globalAlpha=GA;
    // Namen unten in einer Zeile: Farbpunkt, Station, Tempo (West → Ost). Passt es nicht, nur Kürzel
    // und Tempo; reicht auch das nicht, „+ N weitere“. Maus auf einem Punkt oder einem Namen hebt beide hervor.
    { const fr=frameTile(), y=fr.y+fr.h-LEGH/2-2, x0=fr.x+16, maxW=LY.stX1 ? Math.max(120, LY.stX1()+30-x0) : fr.w-32;   // Seitenhintergrund: nur links der Kachel
      const list=pts.filter(o=>{ const s=o.s; return (s.on&&s.up>0)||eigene.has(s.c); }).sort((a,b)=>(eigene.has(b.s.c)-eigene.has(a.s.c)) || a.s.lon-b.s.lon);   // eigene Station immer zuerst
      if (hover && !list.some(o=>o.s===hover)){ const o=pts.find(q=>q.s===hover); if(o) list.push(o); }   // Name unter der Maus hinten anhängen (Zeile springt nicht)
      if (!LY.bg){ ctx.strokeStyle="rgba(120,170,255,0.14)"; ctx.lineWidth=1; ctx.beginPath(); ctx.moveTo(fr.x+12,fr.y+fr.h-LEGH-4); ctx.lineTo(fr.x+fr.w-12,fr.y+fr.h-LEGH-4); ctx.stroke(); }
      ctx.font="12px system-ui,sans-serif";
      const txt=(s,short)=>{ const act=s.on&&s.up>0, own=eigene.has(s.c), sp=act?(s.unk?TR("lädt","uploading"):nf(s.up,1)+" MB/s"):(own&&s.gb>0?TR("fertig","done"):"");
        return (opts.namesOnly ? s.n : short ? s.c : s.c+" "+s.n)+(own?(short?TR(" (deine)"," (yours)"):TR(" (deine Station)"," (your station)")):"")+(sp?" · "+sp:""); };
      const width=t=>ctx.measureText(t).width+12+18;   // Punkt + Abstand
      const mk=sh=>list.map(o=>{ const t=txt(o.s,sh); return {o,t,w:width(t)}; });   // Breite einmal messen
      let short=false, items=mk(false);
      if (items.reduce((a,i)=>a+i.w,0)>maxW){ short=true; items=mk(true); }
      const total=()=>items.reduce((a,i)=>a+i.w,0);
      let more=0;   // Platz für „+ N weitere“; zuerst fremde Stationen von Osten her weglassen, die eigene bleibt
      if (total()>maxW) while(items.some(it=>!eigene.has(it.o.s.c)) && total()+90>maxW){ let i=items.length-1; while(i>0 && eigene.has(items[i].o.s.c)) i--; items.splice(i,1); more++; }
      legHit.length=0;
      let x=x0;
      for(const it of items){ const s=it.o.s, hl=s===hover||s===legHover;
        ctx.globalAlpha=GA*(1); ctx.fillStyle=`hsl(${s.h},100%,${hl?70:60}%)`; ctx.shadowColor=`hsl(${s.h},100%,60%)`; ctx.shadowBlur=hl?10:4;
        ctx.beginPath(); ctx.arc(x+5,y,hl?5:4,0,6.283); ctx.fill(); ctx.shadowBlur=0;
        ctx.fillStyle=hl?`hsla(${s.h},100%,85%,1)`:`hsla(${s.h},100%,78%,0.95)`; ctx.fillText(it.t,x+14,y+4);
        const w=it.w; legHit.push([x,y-10,w-10,20,s]); x+=w; }
      if (more){ ctx.fillStyle="rgba(170,195,230,0.8)"; ctx.fillText("+ "+more+TR(" weitere"," more"),x,y+4); }
      if (!items.length && !more){ ctx.fillStyle="rgba(170,195,230,0.55)"; ctx.fillText(TR("Gerade lädt keine Station hoch.","No station is uploading right now."),x0,y+4); }
      if (legHover){ const o=pts.find(q=>q.s===legHover); if(o){ ctx.strokeStyle=`hsla(${legHover.h},100%,75%,0.9)`; ctx.lineWidth=1.2; ctx.beginPath(); ctx.arc(o.x,o.y,8,0,6.283); ctx.stroke(); } } }
    ctx.globalAlpha=1;   // Cloud-Beschriftung immer sichtbar
    const totGB=ST.reduce((a,s)=>a+s.gb,0);
    ctx.textAlign="center"; ctx.font="600 14px system-ui,sans-serif"; ctx.fillStyle="rgba(235,244,255,0.95)";
    ctx.shadowColor="#9fd8ff"; ctx.shadowBlur=10; ctx.fillText("CoBiS-Cloud",cL[0],cL[1]-rs*1.12-24); ctx.shadowBlur=0;
    ctx.font="12px system-ui,sans-serif"; ctx.fillStyle="rgba(170,195,230,0.85)";
    const qt=quota>=1e12 ? nf(quota/1e12,1)+" TB" : nf(quota/1e9,0)+" GB";
    ctx.fillText(nf(totGB,totGB<1?2:1)+TR(" GB von "," GB of ")+qt,cL[0],cL[1]-rs*1.12-8);
    if (staleAt){ ctx.fillStyle="rgba(240,190,120,0.85)"; ctx.fillText(TR("Stand von ","as of ")+staleAt,cL[0],cL[1]-rs*1.12-40-12); }
    ctx.globalAlpha=GA; DBPULSE=Math.max(0,DBPULSE-dt*0.8);
    ctx.globalCompositeOperation="lighter";
    for(let i=DBP.length-1;i>=0;i--){ const q=DBP[i]; q.t+=dt*0.55; if(q.t>=1){DBP.splice(i,1);continue}
      q.a+=dt*(2.2+3*q.t); const rr=q.r*(1-q.t*q.t);
      const x=rn[0]+Math.cos(q.a)*rr, y=rn[1]+Math.sin(q.a)*rr*0.55;
      ctx.globalAlpha=GA*(0.9*(1-q.t*0.6)); ctx.fillStyle=hsl(q.h,68); ctx.beginPath(); ctx.arc(x,y,2.2*(1-q.t*0.5),0,6.283); ctx.fill(); }
    ctx.globalAlpha=GA*(1);
    { const pr=7+3*DBPULSE+(on?Math.sin(T*3)*0.8:0); const sz=pr*4; ctx.globalAlpha=GA*(on?0.55+0.35*DBPULSE:0.25);
      ctx.drawImage(sprite(165), rn[0]-sz, rn[1]-sz, sz*2, sz*2); ctx.globalAlpha=GA*(1);
      ctx.fillStyle=on?"#c8fff0":"rgba(200,255,240,0.5)"; ctx.beginPath(); ctx.arc(rn[0],rn[1],pr*0.55,0,6.283); ctx.fill();
      ctx.lineWidth=1; ctx.setLineDash([5,4]);
      for(const [rx,sp,al] of [[20,0.5,0.55],[29,-0.3,0.35]]){ ctx.lineDashOffset=T*sp*20;
        ctx.strokeStyle=`rgba(90,255,210,${(on?1:0.4)*al})`; ctx.beginPath(); ctx.ellipse(rn[0],rn[1],rx,rx*0.42,0,0,6.283); ctx.stroke(); }
      ctx.setLineDash([]); }
    ctx.globalCompositeOperation="source-over";
    ctx.shadowColor="#3dffc8"; ctx.shadowBlur=8; ctx.fillStyle=on?"#bfffee":"rgba(190,255,238,0.5)"; ctx.font="600 14px system-ui,sans-serif";
    ctx.fillText(RECV.name,rn[0],rn[1]-80); ctx.shadowBlur=0;
    ctx.font="12px system-ui,sans-serif"; ctx.fillStyle="rgba(170,195,230,0.8)";
    ctx.fillText(RECV.ort, rn[0], rn[1]-64);   // über der Datenbank wie bei der Cloud; Ort und Tempo in eigenen Zeilen
    ctx.font="600 15px system-ui,sans-serif"; ctx.fillStyle=on?"rgba(200,255,240,0.95)":"rgba(170,195,230,0.6)";
    ctx.fillText(on ? (RECV.known ? TR("lädt ","downloading ")+nf(RECV.mb,1)+" MB/s" : TR("lädt","downloading")) : TR("pausiert","paused"), rn[0], rn[1]-42);
    ctx.textAlign="left";
    ctx.globalAlpha=1;
    ctx.restore();   // Rahmen-Zuschnitt
  }

  const ro = window.ResizeObserver ? new ResizeObserver(()=>resize()) : null;
  if (ro) ro.observe(cv); else addEventListener("resize",resize);
  resize();
  if (!opts.fixed) raf=requestAnimationFrame(loop);
  return {
    update,
    // nur Vorschau (demo): Stationen zuschalten, Download-Tempo einstellen
    demo: DEMOMODE ? {
      stations: ()=>ST.filter(s=>!s.nopos).map(s=>({c:s.c, n:s.n, h:s.h, up:s.on&&s.up>0 ? s.up : 0})),
      setUp(c, on){ const s=stByCode(c); if(!s) return;
        if (on){ s.on=true; if(!s.up) s.up=Math.round((0.6+Math.random()*3.4)*10)/10; if(!s.gb) s.gb=1.5; }
        else s.on=false; },   // Tempo bleibt erhalten (wie in der alten Vorschau)
      setDown(mb){ RECV.mb=Math.max(0,+mb||0); RECV.mbAnim=upEff(RECV.mb); RECV.on=RECV.mb>0; RECV.known=true; },
    } : undefined,
    step: dt=>frame(dt),             // nur Test: ein Bild mit fester Zeit
    level: l=>{ if(l===undefined) return Q.lvl; setLevel(l); },
    stop(){ running=false; if(raf) cancelAnimationFrame(raf); if(ro) ro.disconnect(); if(io) io.disconnect();
      cv.removeEventListener("mousemove",onMove); cv.removeEventListener("mouseleave",onLeave);
      if(PG){ const x=PG.gl.getExtension("WEBGL_lose_context"); if(x) x.loseContext(); PG=null; } },
  };
}
window.CoBiSKarte = {start, STATIONS};
})();
