// Original 16-bit landscape. Run with Node 24 to regenerate the four theme rows.
// The browser uses only the embedded, pre-rendered sprite sheet.
const {writeFileSync} = require('node:fs');
const {deflateSync, crc32} = require('node:zlib');
const {join} = require('node:path');
const W = 320, H = 80;
const palettes = [
  // Seven sky bands, sun, glint, cloud, three ridges, sea, foam, pines,
  // dark rock, shaded rock, cliff light, grass, roof, tiles, plaster, shadow.
  '201f46 332b65 593978 914784 d96283 ff926e ffca77 ffe78a fff8cb be5683 98528b 61437e 393268 604876 d08687 151835 1e1a40 383062 73547b e39859 bd3f53 ff7655 ffe3af b17186',
  '242e49 36476a 45678b 56899e 70b6b0 9bdac3 e7deac ffe3a0 fff9db 73b5b3 537f99 415d82 2f4365 426481 91cac8 1d273f 25304a 344963 637e94 bad192 a73f52 ed6b62 f2e0c5 9caabd',
  '83c4c6 9fd6c6 b8e1c7 d5e6bd f9e6ad ffd98b fdbb70 fffece fffce3 efbb78 c18e72 7e9290 396977 518e93 9fcbc0 143e49 19434d 315c63 657d71 e7b34b b14438 f37342 fce5b0 b89775',
  '7eafea 90c2f5 a3d2ff c1e2ff f1e6d7 ffe4ac ffd493 fff9cd ffffff e8bda9 999bcd 627bbb 365498 518ed3 b8e3ff 192f56 213969 3a5091 637bc1 a3d663 b82e47 ff6b48 fff5cc a394ad',
];
const bayer = [[0,8,2,10],[12,4,14,6],[3,11,1,9],[15,7,13,5]];
const pixels = new Uint8Array(W * H);
const dot = (x,y,c) => { if(x>=0 && x<W && y>=0 && y<H) pixels[y*W+x]=c; };
function rect(x,y,w,h,c) {
  for(let j=0;j<h;j++) for(let i=0;i<w;i++) dot(x+i,y+j,c);
}
function dither(x,y,f) { return bayer[y&3][x&3] < f*16; }
let seed=419;
function rand(n) {
  seed=(Math.imul(seed,1664525)+1013904223)>>>0;
  return Math.floor(seed*n/4294967296);
}

// Dusk, sunset halo, stars and long, broken ribbons of cloud.
const sun=184;
for(let y=0;y<54;y++) for(let x=0;x<W;x++) {
  const radius=Math.hypot(x-sun,y-36);
  const v=Math.max(0,Math.min(6,y/8.7-0.35+Math.max(0,1-radius/46)*1.9));
  const shade=Math.floor(v)+(dither(x,y,(v%1-0.28)*2)?1:0);
  dot(x,y,radius<17 ? (y<33?8:7) : shade);
}
for(let i=0;i<53;i++) {
  const x=rand(W),y=rand(21);
  dot(x,y,i%3?8:5);
  if(i%11===0){rect(x-1,y,3,1,7);rect(x,y-1,1,3,8);}
}
for (const [x,y,n] of [[22,19,66],[78,28,65],[102,16,25],[216,22,48],[279,12,42],[130,37,49],[192,40,30]]) {
  for(let i=0;i<8;i++){
    const dx=rand(n), h=rand(5);
    rect(x+dx,y-h,4+rand(16),h+1,y<22?3:9);
    rect(x+dx,y+1,6+rand(14),1,5);
  }
  rect(x-5,y+3,n/2,1,5);
}
for (const [x,y] of [[146,23],[155,20],[213,31],[220,29]]){
  dot(x,y,12);dot(x+1,y,12);dot(x+2,y+1,12);dot(x+3,y,12);
}

// Ridges and sunlit facets. Interpolate between hand-placed summits.
function ridge(points,shade,light) {
  let jitter=0;
  for(let i=1;i<points.length;i++) {
    const [x0,y0]=points[i-1], [x1,y1]=points[i];
    for(let x=x0;x<x1;x++) {
      jitter=Math.max(-2,Math.min(2,jitter+rand(3)-1));
      const y=Math.round(y0+(y1-y0)*(x-x0)/(x1-x0))+jitter;
      const lit=(y1>y0)===(x<sun);
      for(let j=y;j<=53;j++) {
        const edge=lit?4+rand(3):1;
        dot(x,j,(j-y<edge && dither(x,j,1-(j-y)/edge))?light:shade);
      }
    }
  }
}
ridge([[0,27],[90,34],[119,23],[142,42],[152,37],[170,48],[188,50],[211,36],[220,40],[244,26],[271,45],[310,22],[320,39]],10,5);
ridge([[0,27],[72,17],[95,38],[111,33],[132,47],[153,45],[168,53],[186,54],[212,46],[226,41],[237,45],[281,27],[320,40]],11,9);
ridge([[0,46],[85,38],[129,50],[161,55],[199,55],[239,45],[269,43],[320,24]],12,11);
rect(0,54,W,26,13);
for(let i=0;i<380;i++) {
  const x=rand(W), y=54+rand(26);
  rect(x,y,rand(9)+1,1,y<63?14:12);
}
for(let y=54;y<80;y++){
  const n=25-Math.floor((y-54)/2);
  for(let k=0;k<5;k++)rect(sun+rand(n*2)-n,y,1+rand(10),1,rand(3)?5:7);
  rect(sun+rand(12)-6,y,2+rand(9),1,8);
}
function pine(x,y,h,c) {
  rect(x,y-h,1,h,c);
  for(let i=2;i<h-1;i++) {
    const r=Math.floor(i*0.2)-(i%4===0?1:0);
    rect(x-r,y-h+i,2*r+1,1,c);
    if(i%3===0)dot(x-r-1,y-h+i,c);
  }
}
for(let x=15;x<146;x+=2)pine(x,57,4+Math.floor((146-x)/6)+rand(6),12);
for(let x=226;x<W;x+=2)pine(x,57,5+rand(10),12);
rect(0,57,159,2,12);rect(228,57,93,2,12);
for(let x=0;x<W;x++){
  if(x>136 && x<210)continue;
  const y=x<150?Math.floor(45+x*0.24):Math.floor(49+Math.max(0,246-x)*0.82);
  const top=y+rand(3);
  const shade=rand(3);
  for(let j=top;j<H;j++){
    const sunward=x>200 && x<248;
    dot(x,j,j===top?19:j<top+3?18:shade===0 || dither(x,j,0.3)?16:sunward && j<top+13?18:17);
  }
}
for(let x=2;x<126;x+=3+rand(6))pine(x,Math.floor(46+x*0.24),rand(16)+Math.floor((132-x)/3),15);
for(let x=279;x<327;x+=4+rand(4))pine(x,55,13+rand(16)+Math.floor((x-280)/2),15);

// Signal tower and keeper's cottage.
function roof(x,y,w) {
  for(let i=0;i<=w;i++){
    rect(x-i,y+i,i*2+1,1,15);
    if(i>0){rect(x-i+1,y+i,i,1,21);rect(x+1,y+i,i-1,1,20);}
  }
  rect(x-w-1,y+w+1,w*2+3,2,15);
}
for(let y=0;y<27;y++){
  const width=5+Math.floor(y/9);
  rect(251-width,25+y,2*width+1,1,15);
  const stripe=(y>5&&y<11)||(y>16&&y<22);
  rect(252-width,25+y,width+1,1,stripe?21:22);
  rect(253,25+y,width-2,1,stripe?20:23);
}
rect(249,45,4,7,15);rect(250,46,2,5,17);
for(let y of [29,39])rect(249,y,2,3,15);
rect(244,16,15,9,15);rect(245,17,13,6,7);
rect(245,18,9,4,8);
for(let x of [248,253,256])rect(x,17,1,6,18);
rect(242,24,19,2,15);rect(242,21,19,1,15);
for(let x of [242,260])rect(x,21,1,4,15);
roof(251,7,7);
rect(251,2,1,6,15);rect(252,2,6,3,21);rect(258,3,3,3,20);
rect(261,42,14,10,15);rect(262,43,12,8,22);rect(264,46,3,5,17);
rect(269,46,3,3,20);rect(269,46,2,2,7);rect(272,35,2,7,15);roof(268,35,7);
for(let x=231;x<300;x++){
  const y=53+Math.floor(Math.max(0,242-x)*0.6);
  rect(x,y,1,2,15); if(rand(3))dot(x,y-1,19);
}
for(let x of [233,238,277,284,295,307,315])pine(x,56+rand(9),10+rand(18),15);
function writeSheet(name, data) {
  const rows=[];
  for(const palette of palettes){
    const colors=palette.split(' ').map(hex=>Buffer.from(hex+'ff','hex'));
    for(let y=0;y<H;y++){
      const row=Buffer.alloc(1+4*W);
      for(let x=0;x<W;x++)colors[data[y*W+x]]?.copy(row,1+x*4);
      rows.push(row);
    }
  }
  writeFileSync(join(__dirname,'../../internal/web/assets',name),Buffer.concat([
    Buffer.from('89504e470d0a1a0a','hex'),
    chunk('IHDR',Buffer.concat([uint(W),uint(H*palettes.length),Buffer.from([8,6,0,0,0])])),
    chunk('IDAT',deflateSync(Buffer.concat(rows))),chunk('IEND',Buffer.alloc(0))
  ]));
}
function uint(n) {const buf=Buffer.alloc(4);buf.writeUInt32BE(n);return buf;}
function chunk(type,bytes) {
  const data=Buffer.concat([Buffer.from(type),bytes]);
  return Buffer.concat([uint(bytes.length),data,uint(crc32(data))]);
}
// Full-frame edge-to-edge panorama for Login and Mobile headers.
writeSheet('coast-full.png', pixels);
// Ordered Bayer fade on the left edge where the wide desktop banner meets display type.
for(let x=0;x<W;x++)for(let y=0;y<H;y++){
  if (x<24 || dither(x,y,(95-x)/71)) pixels[y*W+x]=255;
}
writeSheet('coast.png', pixels);
