using System;

namespace Yunway.Client.Forms
{
    internal static class SessionTabLayout
    {
        // Each slot includes its close button and trailing gap. Zero means menu only.
        public static int[] Fit(int[] preferred, int active, int available, int menuWidth, int minimumTab)
        {
            int total = 0;
            foreach (int width in preferred) total += width;
            if (total <= available) return preferred;

            if (preferred.Length == 1) return new[] { available };
            var widths = new int[preferred.Length];
            int room = Math.Max(0, available - menuWidth);
            if (room < minimumTab || active < 0) return widths;

            // Keep Home pinned when both it and a usable active session fit.
            if (active != 0 && room >= preferred[0] + minimumTab)
            {
                widths[0] = preferred[0];
                room -= widths[0];
            }
            widths[active] = Math.Min(preferred[active], room);
            room -= widths[active];
            for (int i = 0; i < preferred.Length; i++)
            {
                if (widths[i] > 0) continue;
                if (preferred[i] > room) break;
                widths[i] = preferred[i];
                room -= widths[i];
            }
            // If every tab fits after shortening the active title, reclaim the menu slot.
            if (Array.IndexOf(widths, 0) < 0)
                widths[active] = Math.Min(preferred[active], widths[active] + menuWidth);
            return widths;
        }
    }
}
