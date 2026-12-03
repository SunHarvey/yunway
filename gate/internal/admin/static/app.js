// 带 data-confirm 的表单提交前先确认
document.addEventListener("submit", function (e) {
  var msg = e.target.getAttribute("data-confirm");
  if (msg && !window.confirm(msg)) e.preventDefault();
});

const grantForm = document.querySelector("[data-grant-form]");
if (grantForm) {
  const groups = grantForm.querySelectorAll('input[name="group"]');
  const servers = Array.from(grantForm.querySelectorAll('input[name="server"]'), (input) => ({
    input,
    inherited: input.parentElement.querySelector("[data-inherited]"),
    groupLabel: input.parentElement.querySelector("[data-server-group-label]"),
  }));
  const count = grantForm.querySelector("[data-grant-count]");

  const preview = () => {
    const selectedGroups = new Set(Array.from(groups).filter((input) => input.checked).map((input) => input.value));
    const visible = new Set();
    for (const {input, inherited, groupLabel} of servers) {
      const covered = selectedGroups.has(input.dataset.serverGroup);
      inherited.hidden = !covered;
      groupLabel.hidden = covered;
      if (input.checked || covered) visible.add(input.value);
    }
    count.value = visible.size;
  };

  grantForm.addEventListener("change", preview);
  // A reset event fires before the browser restores the saved checkbox defaults.
  grantForm.addEventListener("reset", () => window.setTimeout(preview, 0));
  window.addEventListener("pageshow", preview);
  preview();
}

const grantUser = document.querySelector("[data-grant-user]");
if (grantUser) {
  grantUser.elements.user.addEventListener("change", () => grantUser.requestSubmit());
}

const serverCreate = document.querySelector("[data-server-create]");
if (serverCreate) {
  const group = serverCreate.elements.group;
  const notice = serverCreate.querySelector("[data-group-notice]");
  const defaultNotice = notice.textContent;
  const counts = new Map(Array.from(group.list.options, (option) => [option.value, option.dataset.groupUsers]));
  const preview = () => {
    const name = group.value.trim();
    notice.textContent = counts.has(name)
      ? `加入「${name}」后，已有 ${counts.get(name)} 位用户会因分组授权自动获得访问权限。`
      : defaultNotice;
  };
  group.addEventListener("input", preview);
  window.addEventListener("pageshow", preview);
  preview();
}
