// Ready functions for the commands that write files.
(function () {
  "use strict";
  // The user of Windows types a\b.csv, others a/b.csv.
  const cut = p => Math.max(p.lastIndexOf("/"), p.lastIndexOf("\\")) + 1;
  const baseName = p => String(p).slice(cut(String(p)));
  const beside = (file, name) => { file = String(file); return file.slice(0, cut(file)) + name; };
  const inFolder = (folder, name) => { folder = String(folder); return folder === "" ? String(name) : /[\/\\]$/.test(folder) ? folder + name : folder + "/" + name; };
  const safeName = text => {
    let s = String(text ?? "").replace(/[\x00-\x1f\x7f-\x9f<>:"\/\\|?*]+/g, "-").replace(/[\u00a0\u2000-\u200f\u2028-\u202f\u205f-\u206f\u3000\ufeff]+/g, " ").trim().replace(/[. ]+$/, "").replace(/^[.-]+(?=.)/, "");
    if (s === "" || s === "-" || /^\.+$/.test(s)) s = "empty";
    if (/^(con|prn|aux|nul|com[0-9]|lpt[0-9]|conin\$|conout\$|clock\$) *(\.|$)/i.test(s)) s = "_" + s;
    return Array.from(s).slice(0, 60).join("").replace(/[. ]+$/, "");
  };
  Object.assign(globalThis, { baseName, beside, inFolder, safeName });
})();
