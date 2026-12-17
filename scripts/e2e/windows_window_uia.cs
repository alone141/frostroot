// What windows-window's driver asks of Windows UI Automation, through the
// COM interface a screen reader uses (IUIAutomation, in UIAutomationCore).
// .NET's own System.Windows.Automation is not used: its client-side
// providers do not load in every PowerShell, and without them every Win32
// control is a "pane".
//
// Only the methods the driver calls are declared. A method named
// _VtblGapN_M stands for M methods of the interface that are not called,
// in the order UIAutomationClient.h declares them.
using System;
using System.Collections.Generic;
using System.Runtime.InteropServices;
using System.Text;

namespace Frostroot.E2E
{
    [ComImport, Guid("30cbe57d-d9d0-452a-ab13-7ac5ac4825ee"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IUIAutomation
    {
        void _VtblGap1_3(); // CompareElements, CompareRuntimeIds, GetRootElement
        IUIAutomationElement ElementFromHandle(IntPtr window);
        void _VtblGap2_14(); // ElementFromPoint ... CreateCacheRequest
        IUIAutomationCondition CreateTrueCondition();
    }

    [ComImport, Guid("d22108aa-8ac5-49a5-837b-37bbb3d7591e"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IUIAutomationElement
    {
        void _VtblGap1_3(); // SetFocus, GetRuntimeId, FindFirst
        IUIAutomationElementArray FindAll(int scope, IUIAutomationCondition condition);
        void _VtblGap2_3(); // FindFirstBuildCache, FindAllBuildCache, BuildUpdatedCache
        [return: MarshalAs(UnmanagedType.Struct)]
        object GetCurrentPropertyValue(int property);
        void _VtblGap3_5(); // GetCurrentPropertyValueEx ... GetCachedPatternAs
        [return: MarshalAs(UnmanagedType.IUnknown)]
        object GetCurrentPattern(int pattern);
    }

    [ComImport, Guid("14314595-b4bc-4055-95f2-58f2e42c9855"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IUIAutomationElementArray
    {
        int Length { get; }
        IUIAutomationElement GetElement(int index);
    }

    [ComImport, Guid("352ffba8-0973-437c-a61f-f64cafd81df9"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IUIAutomationCondition
    {
    }

    [ComImport, Guid("fb377fbe-8ea6-46d5-9c73-6499642d3059"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IUIAutomationInvokePattern
    {
        void Invoke();
    }

    [ComImport, Guid("a94cd8b1-0844-4cd6-9d2d-640537ab39e9"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IUIAutomationValuePattern
    {
        void SetValue([MarshalAs(UnmanagedType.BStr)] string value);
    }

    [ComImport, Guid("0faef453-9208-43ef-bbb2-3b485177864f"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IUIAutomationWindowPattern
    {
        void Close();
    }

    [ComImport, Guid("ff48dba4-60ef-4201-aa87-54103eef594e")]
    class CUIAutomation
    {
    }

    // A control as UI Automation describes it.
    public class Control
    {
        internal IUIAutomationElement Element;
        // Kind is the control type by its name in UI Automation: "Button",
        // "Edit", "Text", "List", "Tab", "TabItem", ...
        public string Kind;
        public string Class;
        public string Name;
        // Id is the control's identifier in its window: for a control of a
        // Windows dialog, the number the dialog gives it, such as 1 for OK.
        public string Id;

        // Press presses a button, as Enter or a click does.
        public void Press()
        {
            ((IUIAutomationInvokePattern)Element.GetCurrentPattern(10000)).Invoke();
        }

        // SetValue replaces the text of a field.
        public void SetValue(string value)
        {
            ((IUIAutomationValuePattern)Element.GetCurrentPattern(10002)).SetValue(value);
        }

        // Close closes a window with its own close.
        public void Close()
        {
            ((IUIAutomationWindowPattern)Element.GetCurrentPattern(10009)).Close();
        }
    }

    public static class Uia
    {
        const int NameProperty = 30005, ControlTypeProperty = 30003, ClassNameProperty = 30012, AutomationIdProperty = 30011;
        const int Descendants = 4;

        static readonly Dictionary<int, string> Kinds = new Dictionary<int, string> {
            {50000, "Button"}, {50002, "CheckBox"}, {50003, "ComboBox"}, {50004, "Edit"}, {50007, "ListItem"},
            {50008, "List"}, {50012, "ProgressBar"}, {50018, "Tab"}, {50019, "TabItem"}, {50020, "Text"},
            {50025, "Custom"}, {50026, "Group"}, {50028, "DataGrid"}, {50029, "DataItem"}, {50030, "Document"},
            {50032, "Window"}, {50033, "Pane"}, {50034, "Header"}, {50035, "HeaderItem"}, {50014, "ScrollBar"},
            {50027, "Thumb"}, {50037, "TitleBar"}, {50010, "MenuBar"}, {50011, "MenuItem"},
        };

        delegate bool EnumProc(IntPtr window, IntPtr parameter);

        [DllImport("user32.dll")]
        static extern bool EnumWindows(EnumProc proc, IntPtr parameter);

        [DllImport("user32.dll")]
        static extern uint GetWindowThreadProcessId(IntPtr window, out uint process);

        [DllImport("user32.dll", CharSet = CharSet.Unicode)]
        static extern int GetClassName(IntPtr window, StringBuilder name, int max);

        // WindowsOf returns the handles of the top-level windows of a process
        // whose class starts with prefix, shown or not.
        public static IntPtr[] WindowsOf(int process, string prefix)
        {
            List<IntPtr> found = new List<IntPtr>();
            EnumWindows(delegate (IntPtr window, IntPtr parameter)
            {
                uint owner;
                GetWindowThreadProcessId(window, out owner);
                StringBuilder name = new StringBuilder(256);
                GetClassName(window, name, 256);
                if (owner == (uint)process && name.ToString().StartsWith(prefix))
                {
                    found.Add(window);
                }
                return true;
            }, IntPtr.Zero);
            return found.ToArray();
        }

        static Control Describe(IUIAutomationElement element)
        {
            int kind = Convert.ToInt32(element.GetCurrentPropertyValue(ControlTypeProperty));
            string kindName;
            if (!Kinds.TryGetValue(kind, out kindName))
            {
                kindName = kind.ToString();
            }
            return new Control {
                Element = element,
                Kind = kindName,
                Class = Convert.ToString(element.GetCurrentPropertyValue(ClassNameProperty)),
                Name = Convert.ToString(element.GetCurrentPropertyValue(NameProperty)),
                Id = Convert.ToString(element.GetCurrentPropertyValue(AutomationIdProperty)),
            };
        }

        // Window returns the window itself, and Controls everything in it, in
        // the order UI Automation walks it.
        public static Control Window(IntPtr window)
        {
            IUIAutomation automation = (IUIAutomation)new CUIAutomation();
            return Describe(automation.ElementFromHandle(window));
        }

        // UIA_E_ELEMENTNOTAVAILABLE: an element went away while it was read.
        const int ElementNotAvailable = unchecked((int)0x80040201);
        // UIA_E_TIMEOUT: the window's thread did not answer in time.
        const int Timeout = unchecked((int)0x80131505);
        const int WalkTries = 50, WalkPauseMilliseconds = 100;

        // Controls walks the window again when a control goes away during
        // the walk, as when the window replaces one screen's controls with
        // the next one's: a walk is one screen, never half of two. It also
        // walks again when the window's thread is busy for a moment, as
        // right after Windows' folder dialog closes on it. After WalkTries
        // walks in a row that each failed so, the error stands: a window
        // that stays busy still fails the run.
        public static Control[] Controls(IntPtr window)
        {
            for (int attempt = 1; ; attempt++)
            {
                try
                {
                    return Walk(window);
                }
                catch (COMException error)
                {
                    if ((error.ErrorCode != ElementNotAvailable && error.ErrorCode != Timeout) || attempt == WalkTries)
                    {
                        throw;
                    }
                    System.Threading.Thread.Sleep(WalkPauseMilliseconds);
                }
            }
        }

        static Control[] Walk(IntPtr window)
        {
            IUIAutomation automation = (IUIAutomation)new CUIAutomation();
            IUIAutomationElementArray all = automation.ElementFromHandle(window).FindAll(Descendants, automation.CreateTrueCondition());
            Control[] controls = new Control[all.Length];
            for (int index = 0; index < controls.Length; index++)
            {
                controls[index] = Describe(all.GetElement(index));
            }
            return controls;
        }
    }
}
