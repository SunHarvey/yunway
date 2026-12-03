using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Text;

namespace Yunway.Client.Services
{
    // 云栈登录密码使用当前 Windows 用户的本机凭据管理器，与 RDP 凭据缓存独立。
    internal sealed class LoginPasswordStore
    {
        private const uint GenericCredential = 1;
        private const uint PersistOnLocalMachine = 2;
        private const int NotFound = 1168;
        private readonly string _target;
        private readonly string _username;

        public LoginPasswordStore(string gateUrl, string username)
        {
            _username = username.Trim();
            _target = "Yunway/Login/" + ApiClient.NormalizeBaseUrl(gateUrl) + "/" + _username.ToLowerInvariant();
        }

        public bool HasPassword => TryRead(false, out _);
        public string ReadPassword() => TryRead(true, out var password) ? password : null;

        private bool TryRead(bool includePassword, out string password)
        {
            password = null;
            if (!CredReadW(_target, GenericCredential, 0, out var entry))
            {
                int error = Marshal.GetLastWin32Error();
                if (error == NotFound) return false;
                throw new Win32Exception(error);
            }
            try
            {
                var cred = Marshal.PtrToStructure<Credential>(entry);
                if (cred.Blob == IntPtr.Zero || cred.BlobSize <= 0 || cred.BlobSize % 2 != 0) return false;
                if (includePassword) password = Marshal.PtrToStringUni(cred.Blob, cred.BlobSize / 2);
                return true;
            }
            finally { CredFree(entry); }
        }

        public void Save(string password)
        {
            var blob = Encoding.Unicode.GetBytes(password);
            var pin = GCHandle.Alloc(blob, GCHandleType.Pinned);
            try
            {
                var cred = new Credential { Type = GenericCredential, Target = _target, UserName = _username,
                    Persist = PersistOnLocalMachine, BlobSize = blob.Length, Blob = pin.AddrOfPinnedObject() };
                if (!CredWriteW(ref cred, 0)) throw new Win32Exception(Marshal.GetLastWin32Error());
            }
            finally
            {
                Array.Clear(blob, 0, blob.Length);
                pin.Free();
            }
        }

        public void Forget()
        {
            if (CredDeleteW(_target, GenericCredential, 0)) return;
            int error = Marshal.GetLastWin32Error();
            if (error != NotFound) throw new Win32Exception(error);
        }

        [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
        private struct Credential
        {
            public uint Flags, Type;
            public string Target;
            public IntPtr Comment;
            public System.Runtime.InteropServices.ComTypes.FILETIME LastWritten;
            public int BlobSize;
            public IntPtr Blob;
            public uint Persist, AttributeCount;
            public IntPtr Attributes, TargetAlias;
            public string UserName;
        }

        [DllImport("advapi32.dll", CharSet = CharSet.Unicode, ExactSpelling = true, SetLastError = true)]
        private static extern bool CredReadW(string target, uint type, uint flags, out IntPtr entry);
        [DllImport("advapi32.dll", CharSet = CharSet.Unicode, ExactSpelling = true, SetLastError = true)]
        private static extern bool CredWriteW(ref Credential cred, uint flags);
        [DllImport("advapi32.dll", CharSet = CharSet.Unicode, ExactSpelling = true, SetLastError = true)]
        private static extern bool CredDeleteW(string target, uint type, uint flags);
        [DllImport("advapi32.dll", ExactSpelling = true)]
        private static extern void CredFree(IntPtr entry);
    }
}
