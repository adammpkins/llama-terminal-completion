// Ready functions for the commands: the parts that models get wrong most often.
(function (max) {
  "use strict";
  // One call may not make a huge text: it would exist before anyone can stop it.
  for (const name of ["repeat", "padStart", "padEnd"]) {
    const real = String.prototype[name];
    Object.defineProperty(String.prototype, name, { value: function (n, fill) {
      if ((name === "repeat" ? String(this).length * n : n) > max) throw new RangeError("the text gets too long");
      return real.call(this, n, fill);
    } });
  }
  globalThis.console = { log() {}, warn() {}, error() {}, info() {}, debug() {} };
  if (!Object.hasOwn) Object.hasOwn = (o, k) => Object.prototype.hasOwnProperty.call(o, k);
const parseCSV=(t,sep=",")=>{t=String(t).replace(/^\uFEFF/,"");const R=[];let r=[],c="",q=false,any=false;for(let i=0;i<t.length;i++){const h=t[i];if(q){if(h==='"'){if(t[i+1]==='"'){c+='"';i++}else q=false}else c+=h}else if(h==='"'&&c===""){q=true;any=true}else if(h===sep){r.push(c);c="";any=true}else if(h==="\n"||h==="\r"){if(h==="\r"&&t[i+1]==="\n")i++;if(any||c!==""){r.push(c);R.push(r)}r=[];c="";any=false}else c+=h}if(any||c!==""){r.push(c);R.push(r)}return R};
const formatCSV=(rows,sep=",")=>rows.map(r=>r.map(v=>{const s=v===null||v===undefined?"":typeof v==="object"?JSON.stringify(v):String(v);return s.includes(sep)||/["\n\r]/.test(s)?'"'+s.replace(/"/g,'""')+'"':s}).join(sep)).join("\n");
const __d=v=>{const s=String(v??"").trim()||"0";const m=/^([+-]?)(\d*)(?:\.(\d*))?$/.exec(s);if(!m)throw new Error("not a number: "+s);const f=m[3]||"";return[BigInt((m[1]==="-"?"-":"")+((m[2]||"")+f||"0")),f.length]};
const __s=(n,p)=>{const g=n<0n;let t=(g?-n:n).toString().padStart(p+1,"0");return(g?"-":"")+(p?t.slice(0,-p)+"."+t.slice(-p):t)};
const __t=s=>{s=s.includes(".")?s.replace(/\.?0+$/,""):s;return s==="-0"?"0":s};
// Models also write sumExact(a, b). A lone "100" must not be read as 1+0+0.
const sumExact=(...vs)=>{let n=0n,p=0;for(const v of vs.flat()){let[a,b]=__d(v);if(b>p){n*=10n**BigInt(b-p);p=b}else a*=10n**BigInt(p-b);n+=a}return __t(__s(n,p))};
const mulExact=(...vs)=>{let n=1n,p=0;for(const v of vs.flat()){const[a,q]=__d(v);n*=a;p+=q}return __t(__s(n,p))};
const toFixedExact=(v,k)=>{let[n,p]=__d(v);if(p<=k)n*=10n**BigInt(k-p);else{const d=10n**BigInt(p-k),g=n<0n;let a=g?-n:n;a=(a+d/2n)/d;n=g?-a:a}const s=__s(n,k);return/[1-9]/.test(s)?s:s.replace("-","")};
const lines=t=>{const l=String(t).replace(/\r\n/g,"\n").split("\n");if(l[l.length-1]==="")l.pop();return l};
  Object.assign(globalThis, { parseCSV, formatCSV, sumExact, mulExact, toFixedExact, lines });
})(__max);
delete globalThis.__max;
