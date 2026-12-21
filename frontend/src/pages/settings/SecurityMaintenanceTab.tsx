import AccountSecurityPage from "@/pages/account-security";

/** 设置 → 管理员账号：修改管理台登录用户名与密码。 */
export default function SecurityMaintenanceTab() {
  return (
    <div className="space-y-5">
      <AccountSecurityPage embedded />
    </div>
  );
}
