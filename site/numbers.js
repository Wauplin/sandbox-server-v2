// Put measured numbers in the text: <span data-n="key">.
document.querySelectorAll("[data-n]").forEach(n => { n.textContent = DATA.numbers[n.dataset.n]; });
{
  const root = document.getElementById("proof-nums");
  if (root) DATA.proof.forEach(([value, label]) => { const d = document.createElement("div"), a = document.createElement("dt"), b = document.createElement("dd"); a.textContent = value; b.textContent = label; d.append(a, b); root.append(d); });
}
for (const id in DATA.text) { const n = document.getElementById(id); if (n) n.innerHTML = DATA.text[id]; }
