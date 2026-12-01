using System;
using System.Runtime.InteropServices;

namespace Yunway.Client.Services
{
    /// <summary>读取整台电脑多久没有键盘鼠标操作（包括在远程桌面窗口里的操作）。</summary>
    public static class IdleMonitor
    {
        [StructLayout(LayoutKind.Sequential)]
        private struct LASTINPUTINFO
        {
            public uint cbSize;
            public uint dwTime;
        }

        [DllImport("user32.dll")]
        private static extern bool GetLastInputInfo(ref LASTINPUTINFO plii);

        public static TimeSpan IdleTime
        {
            get
            {
                var info = new LASTINPUTINFO { cbSize = (uint)Marshal.SizeOf(typeof(LASTINPUTINFO)) };
                if (!GetLastInputInfo(ref info)) return TimeSpan.Zero;
                uint now = unchecked((uint)Environment.TickCount);
                uint idle = unchecked(now - info.dwTime);
                return TimeSpan.FromMilliseconds(idle);
            }
        }
    }
}
