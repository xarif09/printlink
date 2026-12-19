// PrintLink — Windows app window. Talks to the PrintLink engine on 127.0.0.1.
// Build: csc /target:winexe /win32icon:app.ico /r:System.Web.Extensions.dll PrintLinkUI.cs
using System;
using System.Collections;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Net;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;

[assembly: System.Reflection.AssemblyTitle("PrintLink")]
[assembly: System.Reflection.AssemblyProduct("PrintLink")]
[assembly: System.Reflection.AssemblyVersion("2.0.0.0")]

namespace PrintLink
{
    static class Program
    {
        public static string Base = "http://127.0.0.1:8631";
        [STAThread]
        static void Main(string[] args)
        {
            bool tray = false; string snap = null;
            foreach (var a in args)
            {
                if (a == "--tray") tray = true;
                else if (a.StartsWith("--snap=")) snap = a.Substring(7);
                else if (a.StartsWith("http://127.0.0.1:")) Base = a;
            }
            if (snap != null) { Application.EnableVisualStyles(); Application.SetCompatibleTextRenderingDefault(false); var sf = new MainForm(false); sf.SnapDir = snap; Application.Run(sf); return; }
            bool created;
            var mutex = new Mutex(true, "PrintLinkUI_Single", out created);
            var show = new EventWaitHandle(false, EventResetMode.AutoReset, "PrintLinkUI_Show");
            if (!created) { if (!tray) show.Set(); return; }
            Application.EnableVisualStyles();
            Application.SetCompatibleTextRenderingDefault(false);
            var f = new MainForm(tray);
            var t = new Thread(() => { while (true) { show.WaitOne(); try { f.BeginInvoke(new Action(f.ShowFront)); } catch { } } });
            t.IsBackground = true; t.Start();
            Application.Run(f);
            GC.KeepAlive(mutex);
        }
    }

    // ---------- engine API ----------
    class ApiError : Exception { public ApiError(string m) : base(m) { } }

    static class Api
    {
        static JavaScriptSerializer js = new JavaScriptSerializer { MaxJsonLength = int.MaxValue };
        public static object Call(string path, object body)
        {
            var req = (HttpWebRequest)WebRequest.Create(Program.Base + path);
            req.Headers["X-PrintLink"] = "1";
            req.Timeout = 6 * 60 * 1000;
            req.ReadWriteTimeout = 6 * 60 * 1000;
            req.Proxy = null;
            if (body != null)
            {
                req.Method = "POST";
                req.ContentType = "application/json; charset=utf-8";
                var b = Encoding.UTF8.GetBytes(js.Serialize(body));
                using (var s = req.GetRequestStream()) s.Write(b, 0, b.Length);
            }
            try
            {
                using (var resp = (HttpWebResponse)req.GetResponse())
                using (var r = new StreamReader(resp.GetResponseStream(), Encoding.UTF8))
                    return js.DeserializeObject(r.ReadToEnd());
            }
            catch (WebException ex)
            {
                if (ex.Response != null)
                {
                    using (var r = new StreamReader(ex.Response.GetResponseStream(), Encoding.UTF8))
                    {
                        var d = js.DeserializeObject(r.ReadToEnd()) as Dictionary<string, object>;
                        if (d != null && d.ContainsKey("error")) throw new ApiError(Convert.ToString(d["error"]));
                    }
                }
                throw new ApiError("ติดต่อโปรแกรม PrintLink เบื้องหลังไม่ได้");
            }
        }
        public static object Post(string path, object body) { return Call(path, body ?? new Dictionary<string, object>()); }
        public static Dictionary<string, object> State() { return (Dictionary<string, object>)Call("/api/state", null); }
    }

    static class J
    {
        public static string S(object d, string k) { var x = d as Dictionary<string, object>; return x != null && x.ContainsKey(k) && x[k] != null ? Convert.ToString(x[k]) : ""; }
        public static bool B(object d, string k) { var x = d as Dictionary<string, object>; return x != null && x.ContainsKey(k) && x[k] is bool && (bool)x[k]; }
        public static long N(object d, string k) { var x = d as Dictionary<string, object>; return x != null && x.ContainsKey(k) && x[k] != null ? Convert.ToInt64(x[k]) : 0; }
        public static Dictionary<string, object> D(object d, string k) { var x = d as Dictionary<string, object>; return x != null && x.ContainsKey(k) ? x[k] as Dictionary<string, object> : null; }
        public static List<Dictionary<string, object>> L(object d, string k)
        {
            var res = new List<Dictionary<string, object>>();
            var x = d as Dictionary<string, object>;
            if (x == null || !x.ContainsKey(k) || x[k] == null) return res;
            var arr = x[k] as IEnumerable;
            if (arr == null) return res;
            foreach (var o in arr) { var e = o as Dictionary<string, object>; if (e != null) res.Add(e); }
            return res;
        }
        public static List<string> SL(object d, string k)
        {
            var res = new List<string>();
            var x = d as Dictionary<string, object>;
            if (x == null || !x.ContainsKey(k) || x[k] == null) return res;
            foreach (var o in (IEnumerable)x[k]) res.Add(Convert.ToString(o));
            return res;
        }
        public static string Size(long b)
        {
            if (b < 1024) return b + " ไบต์";
            if (b < 1024 * 1024) return (b / 1024.0).ToString("0.#") + " KB";
            if (b < 1024L * 1024 * 1024) return (b / 1048576.0).ToString("0.#") + " MB";
            return (b / 1073741824.0).ToString("0.##") + " GB";
        }
        public static string Time(long unix)
        {
            if (unix <= 0) return "";
            return new DateTime(1970, 1, 1, 0, 0, 0, DateTimeKind.Utc).AddSeconds(unix).ToLocalTime().ToString("d/M/yyyy HH:mm");
        }
        public static Dictionary<string, object> O(params object[] kv)
        {
            var d = new Dictionary<string, object>();
            for (int i = 0; i + 1 < kv.Length; i += 2) d[(string)kv[i]] = kv[i + 1];
            return d;
        }
    }

    // ---------- shell icons ----------
    static class Shell
    {
        [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
        struct SHFILEINFO { public IntPtr hIcon; public int iIcon; public uint attr; [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 260)] public string name; [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 80)] public string type; }
        [DllImport("shell32.dll", CharSet = CharSet.Unicode)]
        static extern IntPtr SHGetFileInfo(string path, uint attr, ref SHFILEINFO info, uint size, uint flags);
        [DllImport("user32.dll")] static extern bool DestroyIcon(IntPtr h);
        const uint ICON = 0x100, SMALL = 0x1, USEATTR = 0x10, TYPENAME = 0x400;
        static Dictionary<string, string> types = new Dictionary<string, string>();
        public static string Key(string name, bool dir) { return dir ? ":dir" : Path.GetExtension(name).ToLowerInvariant(); }
        public static void Ensure(ImageList il, string key)
        {
            if (il.Images.ContainsKey(key)) return;
            var info = new SHFILEINFO();
            string p = key == ":dir" ? "folder" : "file" + key;
            uint attr = key == ":dir" ? 0x10u : 0x80u;
            SHGetFileInfo(p, attr, ref info, (uint)Marshal.SizeOf(info), ICON | SMALL | USEATTR | TYPENAME);
            if (info.hIcon != IntPtr.Zero) { il.Images.Add(key, (Icon)Icon.FromHandle(info.hIcon).Clone()); DestroyIcon(info.hIcon); }
            types[key] = string.IsNullOrEmpty(info.type) ? (key == ":dir" ? "โฟลเดอร์" : "ไฟล์") : info.type;
        }
        public static string Type(string key) { string t; return types.TryGetValue(key, out t) ? t : ""; }
    }

    class NodeInfo { public string Kind, Group, Id, Name; }

    // ---------- main window ----------
    class MainForm : Form
    {
        TreeView tree = new TreeView();
        Panel content = new Panel();
        ToolStrip tools = new ToolStrip();
        StatusStrip status = new StatusStrip();
        ToolStripStatusLabel stLeft = new ToolStripStatusLabel(), stRight = new ToolStripStatusLabel();
        ToolStripProgressBar stBar = new ToolStripProgressBar();
        NotifyIcon trayIcon = new NotifyIcon();
        System.Windows.Forms.Timer timer = new System.Windows.Forms.Timer();
        public Dictionary<string, object> St;
        string treeSig = "";
        int lastReq = -1;
        bool startHidden, reallyExit;
        Control view;
        public FolderView Folder;
        public string SnapDir;

        // test helper: save a picture of every page of the window, then close
        void Snap()
        {
            var nodes = new List<TreeNode>();
            foreach (TreeNode r in tree.Nodes) { nodes.Add(r); foreach (TreeNode g in r.Nodes) { nodes.Add(g); foreach (TreeNode c in g.Nodes) nodes.Add(c); } }
            int i = 0;
            var t = new System.Windows.Forms.Timer { Interval = 4000 };
            Action shot = null;
            shot = () =>
            {
                if (i > 0)
                {
                    using (var bmp = new Bitmap(Width, Height)) { DrawToBitmap(bmp, new Rectangle(0, 0, Width, Height)); bmp.Save(Path.Combine(SnapDir, (i - 1).ToString("00") + ".png")); }
                }
                if (i >= nodes.Count) { t.Stop(); reallyExit = true; Close(); return; }
                tree.SelectedNode = nodes[i]; i++;
            };
            t.Tick += (s, e) => shot();
            t.Start();
        }

        public MainForm(bool tray)
        {
            startHidden = tray;
            Text = "PrintLink";
            Font = new Font("Segoe UI", 10f);
            Size = new Size(1100, 720);
            MinimumSize = new Size(820, 520);
            StartPosition = FormStartPosition.CenterScreen;
            try { Icon = Icon.ExtractAssociatedIcon(Application.ExecutablePath); } catch { }

            tools.GripStyle = ToolStripGripStyle.Hidden;
            tools.Padding = new Padding(6, 4, 6, 4);
            tools.Items.Add(Btn("สร้างกลุ่ม", (s, e) => CreateGroup()));
            tools.Items.Add(Btn("เข้ากลุ่ม", (s, e) => JoinGroup()));
            tools.Items.Add(new ToolStripSeparator());
            tools.Items.Add(Btn("ตั้งชื่อเครื่องนี้", (s, e) => RenameDevice()));

            tree.Dock = DockStyle.Fill;
            tree.HideSelection = false;
            tree.ShowLines = false;
            tree.FullRowSelect = true;
            tree.ItemHeight = 28;
            tree.ImageList = TreeIcons();
            tree.AfterSelect += (s, e) => ShowNode(e.Node);
            tree.BorderStyle = BorderStyle.None;

            var split = new SplitContainer { Dock = DockStyle.Fill, FixedPanel = FixedPanel.Panel1 };
            split.Panel1.Controls.Add(tree);
            split.Panel2.Controls.Add(content);
            content.Dock = DockStyle.Fill;
            content.Padding = new Padding(0);

            status.Items.Add(stLeft); stLeft.Spring = true; stLeft.TextAlign = ContentAlignment.MiddleLeft;
            status.Items.Add(stBar); stBar.Visible = false; stBar.Width = 160;
            status.Items.Add(stRight);

            Controls.Add(split);
            Controls.Add(tools);
            Controls.Add(status);
            Load += (s, e) => { split.SplitterDistance = 290; };

            trayIcon.Icon = Icon ?? SystemIcons.Application;
            trayIcon.Text = "PrintLink";
            trayIcon.Visible = true;
            var menu = new ContextMenuStrip();
            menu.Items.Add("เปิด PrintLink", null, (s, e) => ShowFront());
            menu.Items.Add("ปิดหน้าต่างนี้ (PrintLink ยังทำงานเบื้องหลัง)", null, (s, e) => { reallyExit = true; Close(); });
            trayIcon.ContextMenuStrip = menu;
            trayIcon.DoubleClick += (s, e) => ShowFront();
            trayIcon.BalloonTipClicked += (s, e) => ShowFront();

            FormClosing += (s, e) =>
            {
                if (!reallyExit && e.CloseReason == CloseReason.UserClosing)
                {
                    e.Cancel = true; Hide();
                }
            };
            FormClosed += (s, e) => { trayIcon.Visible = false; };

            timer.Interval = 2000;
            timer.Tick += (s, e) => RefreshState();
            timer.Start();
            RefreshState();
            Shown += (s, e) => { if (SnapDir != null) { Directory.CreateDirectory(SnapDir); Snap(); } };
        }

        protected override void SetVisibleCore(bool value)
        {
            if (startHidden && !IsHandleCreated) { CreateHandle(); value = false; }
            base.SetVisibleCore(value);
        }

        public void ShowFront()
        {
            startHidden = false;
            Show();
            if (WindowState == FormWindowState.Minimized) WindowState = FormWindowState.Normal;
            Activate();
            RefreshState();
        }

        static ToolStripButton Btn(string text, EventHandler h) { var b = new ToolStripButton(text); b.Click += h; b.Padding = new Padding(6, 2, 6, 2); return b; }

        ImageList TreeIcons()
        {
            var il = new ImageList { ColorDepth = ColorDepth.Depth32Bit, ImageSize = new Size(20, 20) };
            il.Images.Add("group", Glyph(Color.FromArgb(31, 111, 235), "G"));
            il.Images.Add("joined", Glyph(Color.FromArgb(26, 127, 55), "G"));
            il.Images.Add("pending", Glyph(Color.FromArgb(154, 103, 0), "…"));
            il.Images.Add("root", Glyph(Color.FromArgb(20, 33, 61), "★"));
            il.Images.Add("printer", Glyph(Color.FromArgb(90, 90, 90), "P"));
            Shell.Ensure(il, ":dir");
            il.Images.Add("folder", il.Images[":dir"]);
            return il;
        }

        static Bitmap Glyph(Color c, string t)
        {
            var b = new Bitmap(20, 20);
            using (var g = Graphics.FromImage(b))
            {
                g.SmoothingMode = System.Drawing.Drawing2D.SmoothingMode.AntiAlias;
                using (var br = new SolidBrush(c)) g.FillEllipse(br, 1, 1, 18, 18);
                using (var f = new Font("Segoe UI", 8f, FontStyle.Bold))
                    TextRenderer.DrawText(g, t, f, new Rectangle(0, 0, 20, 20), Color.White, TextFormatFlags.HorizontalCenter | TextFormatFlags.VerticalCenter);
            }
            return b;
        }

        public void SetStatus(string s) { stLeft.Text = s; }

        // ---------- state ----------
        public void RefreshState()
        {
            Dictionary<string, object> s;
            try { s = Api.State(); }
            catch (Exception ex) { SetStatus(ex.Message); return; }
            St = s;
            var groups = J.L(s, "groups");
            var sb = new StringBuilder();
            int reqs = 0;
            foreach (var g in groups)
            {
                sb.Append(J.S(g, "id")).Append(J.S(g, "name")).Append(J.B(g, "pending")).Append(J.B(g, "owner"));
                foreach (var p in J.L(g, "printers")) sb.Append("|p").Append(J.S(p, "name"));
                foreach (var f in J.L(g, "folders")) sb.Append("|f").Append(J.S(f, "id")).Append(J.S(f, "name"));
                reqs += J.L(g, "requests").Count;
            }
            if (sb.ToString() != treeSig) { treeSig = sb.ToString(); BuildTree(groups); }
            if (lastReq >= 0 && reqs > lastReq)
                trayIcon.ShowBalloonTip(5000, "PrintLink", "มีคำขอเข้ากลุ่มใหม่ — เปิดเพื่ออนุมัติ", ToolTipIcon.Info);
            lastReq = reqs;
            var gv = view as GroupPanel;
            if (gv != null) gv.Update(FindGroup(gv.Gid));
            var pv = view as PrinterPanel;
            if (pv != null) pv.Update(FindGroup(pv.Gid));
            UpdateTransfers();
            var problem = J.S(s, "problem");
            var dev = J.D(s, "device");
            stRight.Text = "เครื่องนี้: " + J.S(dev, "name");
            if (problem != "") SetStatus("⚠ " + problem);
            else if (!J.B(s, "ready")) SetStatus("ยังไม่ได้ตั้งค่าเซิร์ฟเวอร์กลาง — ใช้ไฟล์ PrintLink-Setup.exe");
            else if (stLeft.Text.StartsWith("⚠") || stLeft.Text == "") SetStatus("พร้อมใช้งาน");
        }

        void UpdateTransfers()
        {
            var tr = J.L(St, "transfers").Where(t => J.S(t, "state") == "working").ToList();
            if (tr.Count == 0) { stBar.Visible = false; return; }
            long done = 0, total = 0;
            foreach (var t in tr) { done += J.N(t, "done"); total += Math.Max(1, J.N(t, "total")); }
            stBar.Visible = true;
            stBar.Value = (int)Math.Min(100, done * 100 / Math.Max(1, total));
            SetStatus(string.Format("{0} {1} รายการ — {2}%", tr.Any(t => J.B(t, "up")) ? "กำลังอัปโหลด" : "กำลังดาวน์โหลด", tr.Count, stBar.Value));
        }

        public Dictionary<string, object> FindGroup(string gid)
        {
            foreach (var g in J.L(St, "groups")) if (J.S(g, "id") == gid) return g;
            return null;
        }

        void BuildTree(List<Dictionary<string, object>> groups)
        {
            var sel = tree.SelectedNode != null ? tree.SelectedNode.Tag as NodeInfo : null;
            tree.BeginUpdate();
            tree.Nodes.Clear();
            var mine = new TreeNode("กลุ่มที่ฉันสร้าง") { ImageKey = "root", SelectedImageKey = "root", Tag = new NodeInfo { Kind = "mine" } };
            var joined = new TreeNode("กลุ่มที่ฉันเข้าร่วม") { ImageKey = "root", SelectedImageKey = "root", Tag = new NodeInfo { Kind = "joined" } };
            TreeNode reselect = null;
            foreach (var g in groups)
            {
                bool owner = J.B(g, "owner"), pend = J.B(g, "pending");
                string gid = J.S(g, "id");
                string icon = pend ? "pending" : owner ? "group" : "joined";
                var gn = new TreeNode(J.S(g, "name") + (pend ? " (รออนุมัติ)" : "")) { ImageKey = icon, SelectedImageKey = icon, Tag = new NodeInfo { Kind = "group", Group = gid, Name = J.S(g, "name") } };
                foreach (var p in J.L(g, "printers"))
                {
                    var n = new TreeNode(J.S(p, "name")) { ImageKey = "printer", SelectedImageKey = "printer", Tag = new NodeInfo { Kind = "printer", Group = gid, Id = J.S(p, "name"), Name = J.S(p, "name") } };
                    gn.Nodes.Add(n);
                }
                foreach (var f in J.L(g, "folders"))
                {
                    var n = new TreeNode(J.S(f, "name")) { ImageKey = "folder", SelectedImageKey = "folder", Tag = new NodeInfo { Kind = "folder", Group = gid, Id = J.S(f, "id"), Name = J.S(f, "name") } };
                    gn.Nodes.Add(n);
                }
                (owner ? mine : joined).Nodes.Add(gn);
                gn.Expand();
                if (sel != null) foreach (TreeNode n in new[] { gn }.Concat(gn.Nodes.Cast<TreeNode>()))
                    {
                        var t = (NodeInfo)n.Tag;
                        if (t.Kind == sel.Kind && t.Group == sel.Group && t.Id == sel.Id) reselect = n;
                    }
            }
            if (mine.Nodes.Count == 0) mine.Nodes.Add(new TreeNode("ยังไม่มี — กด \"สร้างกลุ่ม\"") { ImageKey = "root", SelectedImageKey = "root", ForeColor = Color.Gray, Tag = new NodeInfo { Kind = "mine" } });
            if (joined.Nodes.Count == 0) joined.Nodes.Add(new TreeNode("ยังไม่มี — กด \"เข้ากลุ่ม\"") { ImageKey = "root", SelectedImageKey = "root", ForeColor = Color.Gray, Tag = new NodeInfo { Kind = "joined" } });
            tree.Nodes.Add(mine); tree.Nodes.Add(joined);
            mine.Expand(); joined.Expand();
            tree.EndUpdate();
            if (reselect != null) { tree.SelectedNode = reselect; }
            else if (view == null || sel != null) tree.SelectedNode = mine.Nodes.Count > 0 ? mine.Nodes[0] : mine;
        }

        NodeInfo shown;
        void ShowNode(TreeNode n)
        {
            var t = n.Tag as NodeInfo;
            if (t == null) return;
            if (shown != null && view != null && t.Kind == shown.Kind && t.Group == shown.Group && t.Id == shown.Id) return;
            shown = t;
            Control v;
            var g = FindGroup(t.Group);
            if (t.Kind == "group" && g != null) v = new GroupPanel(this, g);
            else if (t.Kind == "folder" && g != null) { Folder = new FolderView(this, g, t.Id, t.Name); v = Folder; }
            else if (t.Kind == "printer" && g != null) v = new PrinterPanel(this, g, t.Id);
            else v = new WelcomePanel(this, t.Kind);
            if (!(v is FolderView)) Folder = null;
            content.SuspendLayout();
            if (view != null) { content.Controls.Remove(view); view.Dispose(); }
            view = v; v.Dock = DockStyle.Fill;
            content.Controls.Add(v);
            content.ResumeLayout();
        }

        public void Reselect() { shown = null; if (tree.SelectedNode != null) ShowNode(tree.SelectedNode); }

        // ---------- actions ----------
        public void Run(string busy, Func<object> work, Action<object> done)
        {
            SetStatus(busy);
            Cursor = Cursors.AppStarting;
            var th = new Thread(() =>
            {
                object res = null; Exception err = null;
                try { res = work(); } catch (Exception ex) { err = ex; }
                try
                {
                    BeginInvoke(new Action(() =>
                    {
                        Cursor = Cursors.Default;
                        if (err != null) { SetStatus("ไม่สำเร็จ: " + err.Message); MessageBox.Show(this, err.Message, "PrintLink", MessageBoxButtons.OK, MessageBoxIcon.Warning); }
                        else { SetStatus("เสร็จแล้ว"); if (done != null) done(res); RefreshState(); }
                    }));
                }
                catch { }
            });
            th.IsBackground = true; th.Start();
        }

        void CreateGroup()
        {
            var name = Ask.Text(this, "สร้างกลุ่ม", "ตั้งชื่อกลุ่ม (เช่น ฝ่ายบริหาร, ครอบครัว)", "");
            if (name == null) return;
            Run("กำลังสร้างกลุ่ม...", () => Api.Post("/api/group/create", J.O("name", name)), r =>
            {
                MessageBox.Show(this, "สร้างกลุ่มแล้ว\n\nรหัสกลุ่ม: " + J.S(r, "code") + "\n\nขั้นต่อไป: เลือกเครื่องพิมพ์หรือโฟลเดอร์ที่จะแชร์ แล้วส่งรหัสนี้ให้คนที่จะใช้", "PrintLink");
                treeSig = ""; RefreshState();
                foreach (TreeNode root in tree.Nodes) foreach (TreeNode n in root.Nodes) { var t = n.Tag as NodeInfo; if (t != null && t.Group == J.S(r, "id")) tree.SelectedNode = n; }
            });
        }

        void JoinGroup()
        {
            var code = Ask.Text(this, "เข้ากลุ่ม", "ใส่รหัสกลุ่ม 8 ตัวที่ได้รับ (เช่น ABCD-2345)", "");
            if (code == null) return;
            Run("กำลังส่งคำขอเข้ากลุ่ม...", () => Api.Post("/api/group/join", J.O("code", code)), r =>
                MessageBox.Show(this, "ส่งคำขอแล้ว รอเจ้าของกลุ่มอนุมัติ\nเมื่ออนุมัติแล้ว เครื่องพิมพ์และโฟลเดอร์จะขึ้นให้เอง", "PrintLink"));
        }

        void RenameDevice()
        {
            var name = Ask.Text(this, "ตั้งชื่อเครื่องนี้", "ชื่อที่คนในกลุ่มจะเห็น", J.S(J.D(St, "device"), "name"));
            if (name == null) return;
            Run("กำลังบันทึก...", () => Api.Post("/api/rename", J.O("name", name)), null);
        }
    }

    // ---------- small dialogs ----------
    static class Ask
    {
        public static string Text(IWin32Window owner, string title, string prompt, string value)
        {
            using (var f = new Form { Text = title, FormBorderStyle = FormBorderStyle.FixedDialog, MaximizeBox = false, MinimizeBox = false, StartPosition = FormStartPosition.CenterParent, ClientSize = new Size(440, 150), Font = new Font("Segoe UI", 10f), ShowInTaskbar = false })
            {
                var l = new Label { Text = prompt, Left = 16, Top = 14, Width = 408, Height = 24 };
                var t = new TextBox { Text = value, Left = 16, Top = 44, Width = 408 };
                var ok = new Button { Text = "ตกลง", DialogResult = DialogResult.OK, Left = 248, Top = 96, Width = 84, Height = 32 };
                var no = new Button { Text = "ยกเลิก", DialogResult = DialogResult.Cancel, Left = 340, Top = 96, Width = 84, Height = 32 };
                f.Controls.AddRange(new Control[] { l, t, ok, no });
                f.AcceptButton = ok; f.CancelButton = no;
                if (f.ShowDialog(owner) != DialogResult.OK) return null;
                var s = t.Text.Trim();
                return s == "" ? null : s;
            }
        }
    }

    class WelcomePanel : Panel
    {
        public WelcomePanel(MainForm m, string kind)
        {
            BackColor = Color.White;
            var l = new Label { AutoSize = false, Dock = DockStyle.Fill, Padding = new Padding(30), Font = new Font("Segoe UI", 11f) };
            l.Text = kind == "joined"
                ? "กลุ่มที่เครื่องนี้เข้าร่วม\n\nกด \"เข้ากลุ่ม\" แล้วใส่รหัส 8 ตัวที่ได้จากเจ้าของกลุ่ม\nเมื่อได้รับอนุมัติ เครื่องพิมพ์และโฟลเดอร์ของกลุ่มจะขึ้นทางซ้าย\n\n• เครื่องพิมพ์: สั่งพิมพ์จากโปรแกรมไหนก็ได้ผ่านเครื่องพิมพ์ \"PrintLink - ...\"\n• โฟลเดอร์: เปิดดู ดาวน์โหลด อัปโหลด และลากไฟล์เข้าออกได้เหมือน Explorer"
                : "กลุ่มที่เครื่องนี้สร้าง\n\nกด \"สร้างกลุ่ม\" แล้วตั้งชื่อ จากนั้นเลือกกลุ่มทางซ้ายเพื่อ:\n• เลือกเครื่องพิมพ์และโฟลเดอร์ที่จะแชร์ในกลุ่มนั้น\n• ส่งรหัสกลุ่มให้คนที่จะใช้\n• อนุมัติคำขอ และกำหนดสิทธิ์ของแต่ละคน\n\nแต่ละกลุ่มแชร์ของต่างกันได้ และสร้างได้หลายกลุ่ม";
            Controls.Add(l);
        }
    }

    // ---------- group settings ----------
    class GroupPanel : Panel
    {
        MainForm main; public string Gid; string sig = "";
        FlowLayoutPanel body = new FlowLayoutPanel();
        public GroupPanel(MainForm m, Dictionary<string, object> g)
        {
            main = m; Gid = J.S(g, "id");
            AutoScroll = true; BackColor = Color.White;
            body.FlowDirection = FlowDirection.TopDown; body.WrapContents = false; body.AutoSize = true; body.Padding = new Padding(20, 14, 20, 20);
            Controls.Add(body);
            Update(g);
        }

        static string Sig(Dictionary<string, object> g)
        {
            var js = new JavaScriptSerializer();
            var c = new Dictionary<string, object>(g);
            c.Remove("online");
            return js.Serialize(c);
        }

        public new void Update(Dictionary<string, object> g)
        {
            if (g == null) return;
            var s = Sig(g);
            if (s == sig) return;
            if (ContainsFocus && ActiveControlIsEditing()) return;
            sig = s;
            Build(g);
        }

        bool ActiveControlIsEditing()
        {
            var c = main.ActiveControl;
            return c is TextBox || (c is DataGridView && ((DataGridView)c).IsCurrentCellInEditMode);
        }

        Label H(string t, float size = 11f, bool bold = true) { return new Label { Text = t, AutoSize = true, Font = new Font("Segoe UI", size, bold ? FontStyle.Bold : FontStyle.Regular), Margin = new Padding(0, 14, 0, 6) }; }
        static Button B(string t, EventHandler h) { var b = new Button { Text = t, AutoSize = true, Height = 32, Padding = new Padding(8, 0, 8, 0), Margin = new Padding(0, 0, 8, 0) }; b.Click += h; return b; }
        static FlowLayoutPanel Row(params Control[] cs) { var r = new FlowLayoutPanel { AutoSize = true, WrapContents = false, Margin = new Padding(0, 2, 0, 2) }; r.Controls.AddRange(cs); return r; }

        void Build(Dictionary<string, object> g)
        {
            body.SuspendLayout();
            foreach (Control c in body.Controls.Cast<Control>().ToList()) c.Dispose();
            body.Controls.Clear();
            bool owner = J.B(g, "owner"), pend = J.B(g, "pending");
            string code = J.S(g, "code"), name = J.S(g, "name");
            var title = H(name, 16f); title.Margin = new Padding(0, 0, 0, 4);
            body.Controls.Add(title);
            var codeLbl = new Label { Text = "รหัสกลุ่ม  " + code, AutoSize = true, Font = new Font("Consolas", 14f, FontStyle.Bold), ForeColor = Color.FromArgb(31, 111, 235), Margin = new Padding(0, 6, 14, 0) };
            if (owner)
            {
                body.Controls.Add(Row(codeLbl,
                    B("คัดลอกรหัส", (s, e) => { Clipboard.SetText(code); main.SetStatus("คัดลอกรหัส " + code + " แล้ว — ส่งให้คนที่จะใช้ได้เลย"); }),
                    B("เปลี่ยนชื่อกลุ่ม", (s, e) => { var n = Ask.Text(main, "เปลี่ยนชื่อกลุ่ม", "ชื่อกลุ่มใหม่", name); if (n != null) main.Run("กำลังบันทึก...", () => Api.Post("/api/group/rename", J.O("group", Gid, "name", n)), null); }),
                    B("ลบกลุ่ม", (s, e) => { if (MessageBox.Show(main, "ลบกลุ่ม \"" + name + "\"?\nสมาชิกทุกคนจะใช้เครื่องพิมพ์และโฟลเดอร์ของกลุ่มนี้ไม่ได้อีก", "ลบกลุ่ม", MessageBoxButtons.YesNo, MessageBoxIcon.Warning) == DialogResult.Yes) main.Run("กำลังลบกลุ่ม...", () => Api.Post("/api/group/delete", J.O("group", Gid)), r => main.Reselect()); })));
                BuildRequests(g);
                BuildPrinters(g);
                BuildFolders(g);
                BuildMembers(g);
            }
            else
            {
                body.Controls.Add(codeLbl);
                body.Controls.Add(new Label { AutoSize = true, Margin = new Padding(0, 12, 0, 0), Text = pend ? "ส่งคำขอเข้ากลุ่มแล้ว รอเจ้าของกลุ่มอนุมัติ" : string.Format("เจ้าของกลุ่ม: {0}  ({1})", J.S(g, "owner_name"), J.B(g, "online") ? "ออนไลน์" : "ออฟไลน์") });
                if (!pend)
                {
                    var p = J.D(g, "my_perm");
                    var list = new List<string>();
                    if (J.B(p, "print")) list.Add("พิมพ์"); if (J.B(p, "color")) list.Add("พิมพ์สี"); if (J.B(p, "browse")) list.Add("เปิดดูไฟล์");
                    if (J.B(p, "download")) list.Add("ดาวน์โหลด"); if (J.B(p, "upload")) list.Add("อัปโหลด"); if (J.B(p, "delete")) list.Add("ลบไฟล์");
                    body.Controls.Add(new Label { AutoSize = true, Margin = new Padding(0, 8, 0, 0), Text = "สิทธิ์ของเครื่องนี้: " + (list.Count > 0 ? string.Join(", ", list) : "ไม่มี") });
                    body.Controls.Add(new Label { AutoSize = true, Margin = new Padding(0, 8, 0, 0), ForeColor = Color.DimGray, Text = "เลือกเครื่องพิมพ์หรือโฟลเดอร์ใต้ชื่อกลุ่มทางซ้ายเพื่อใช้งาน" });
                }
                var leave = B(pend ? "ยกเลิกคำขอ" : "ออกจากกลุ่ม", (s, e) => { if (MessageBox.Show(main, "ออกจากกลุ่ม \"" + name + "\"?", "PrintLink", MessageBoxButtons.YesNo) == DialogResult.Yes) main.Run("กำลังออกจากกลุ่ม...", () => Api.Post("/api/group/leave", J.O("group", Gid)), r => main.Reselect()); });
                leave.Margin = new Padding(0, 18, 0, 0);
                body.Controls.Add(leave);
            }
            body.ResumeLayout();
        }

        void BuildRequests(Dictionary<string, object> g)
        {
            var reqs = J.L(g, "requests");
            if (reqs.Count == 0) return;
            var h = H("คำขอเข้ากลุ่ม (" + reqs.Count + ")"); h.ForeColor = Color.FromArgb(154, 103, 0);
            body.Controls.Add(h);
            foreach (var r in reqs)
            {
                string id = J.S(r, "id");
                body.Controls.Add(Row(new Label { Text = J.S(r, "name") + "   " + J.Time(J.N(r, "ts")), AutoSize = true, Width = 300, Margin = new Padding(0, 7, 12, 0) },
                    B("อนุมัติ", (s, e) => main.Run("กำลังอนุมัติ...", () => Api.Post("/api/group/approve", J.O("group", Gid, "id", id, "ok", true)), null)),
                    B("ปฏิเสธ", (s, e) => main.Run("กำลังปฏิเสธ...", () => Api.Post("/api/group/approve", J.O("group", Gid, "id", id, "ok", false)), null))));
            }
        }

        void BuildPrinters(Dictionary<string, object> g)
        {
            body.Controls.Add(H("เครื่องพิมพ์ที่แชร์ในกลุ่มนี้"));
            var mine = J.L(main.St, "my_printers");
            var shared = new HashSet<string>(J.L(g, "printers").Select(p => J.S(p, "name")));
            if (mine.Count == 0) { body.Controls.Add(new Label { Text = "ไม่พบเครื่องพิมพ์ในเครื่องนี้", AutoSize = true, ForeColor = Color.Gray }); return; }
            var cl = new CheckedListBox { CheckOnClick = true, Width = 520, Height = Math.Min(200, 26 * mine.Count + 6), BorderStyle = BorderStyle.FixedSingle, IntegralHeight = false };
            foreach (var p in mine) cl.Items.Add(J.S(p, "name"), shared.Contains(J.S(p, "name")));
            cl.ItemCheck += (s, e) =>
            {
                var names = new List<string>();
                for (int i = 0; i < cl.Items.Count; i++)
                {
                    bool on = i == e.Index ? e.NewValue == CheckState.Checked : cl.GetItemChecked(i);
                    if (on) names.Add((string)cl.Items[i]);
                }
                main.Run("กำลังบันทึกเครื่องพิมพ์ที่แชร์...", () => Api.Post("/api/group/printers", J.O("group", Gid, "printers", names)), null);
            };
            body.Controls.Add(cl);
        }

        void BuildFolders(Dictionary<string, object> g)
        {
            body.Controls.Add(H("โฟลเดอร์ที่แชร์ในกลุ่มนี้"));
            var folders = J.L(g, "folders");
            var lv = new ListView { View = View.Details, FullRowSelect = true, Width = 640, Height = Math.Max(70, Math.Min(220, 26 * folders.Count + 34)), HeaderStyle = ColumnHeaderStyle.Nonclickable };
            lv.Columns.Add("ชื่อที่สมาชิกเห็น", 200); lv.Columns.Add("โฟลเดอร์ในเครื่องนี้", 420);
            foreach (var f in folders) lv.Items.Add(new ListViewItem(new[] { J.S(f, "name"), J.S(f, "path") }) { Tag = f });
            body.Controls.Add(lv);
            Func<List<Dictionary<string, object>>> current = () => folders.Select(f => J.O("id", J.S(f, "id"), "name", J.S(f, "name"), "path", J.S(f, "path"))).ToList();
            body.Controls.Add(Row(
                B("เพิ่มโฟลเดอร์...", (s, e) =>
                {
                    using (var d = new FolderBrowserDialog { Description = "เลือกโฟลเดอร์ที่จะแชร์ในกลุ่มนี้" })
                    {
                        if (d.ShowDialog(main) != DialogResult.OK) return;
                        var nm = Ask.Text(main, "ชื่อโฟลเดอร์", "ชื่อที่สมาชิกจะเห็น", Path.GetFileName(d.SelectedPath.TrimEnd('\\')));
                        if (nm == null) return;
                        var list = current(); list.Add(J.O("name", nm, "path", d.SelectedPath));
                        main.Run("กำลังแชร์โฟลเดอร์...", () => Api.Post("/api/group/folders", J.O("group", Gid, "folders", list)), null);
                    }
                }),
                B("เลิกแชร์โฟลเดอร์ที่เลือก", (s, e) =>
                {
                    if (lv.SelectedItems.Count == 0) return;
                    var id = J.S(lv.SelectedItems[0].Tag, "id");
                    var list = current().Where(f => J.S(f, "id") != id).ToList();
                    main.Run("กำลังบันทึก...", () => Api.Post("/api/group/folders", J.O("group", Gid, "folders", list)), null);
                })));
        }

        static readonly string[] permKeys = { "print", "color", "browse", "download", "upload", "delete" };
        static readonly string[] permNames = { "พิมพ์", "พิมพ์สี", "เปิดดูไฟล์", "ดาวน์โหลด", "อัปโหลด", "ลบ/แก้ไขไฟล์" };

        void BuildMembers(Dictionary<string, object> g)
        {
            var members = J.L(g, "members");
            body.Controls.Add(H("สมาชิกและสิทธิ์ (" + members.Count + ")"));
            var dg = new DataGridView { Width = 800, Height = Math.Min(360, 30 * members.Count + 60), ScrollBars = ScrollBars.Vertical, AllowUserToAddRows = false, AllowUserToDeleteRows = false, RowHeadersVisible = false, SelectionMode = DataGridViewSelectionMode.FullRowSelect, BackgroundColor = Color.White, BorderStyle = BorderStyle.FixedSingle, AutoSizeColumnsMode = DataGridViewAutoSizeColumnsMode.None, EditMode = DataGridViewEditMode.EditOnEnter, ColumnHeadersHeightSizeMode = DataGridViewColumnHeadersHeightSizeMode.AutoSize };
            dg.RowTemplate.Height = 28;
            dg.Columns.Add(new DataGridViewTextBoxColumn { HeaderText = "เครื่อง", Width = 190, ReadOnly = true });
            dg.Columns.Add(new DataGridViewTextBoxColumn { HeaderText = "สถานะ", Width = 90, ReadOnly = true });
            foreach (var pn in permNames) dg.Columns.Add(new DataGridViewCheckBoxColumn { HeaderText = pn, Width = 78 });
            foreach (var m in members)
            {
                var p = J.D(m, "perm");
                bool isOwner = J.S(m, "role") == "owner";
                var row = new object[2 + permKeys.Length];
                row[0] = J.S(m, "name") + (isOwner ? " (เจ้าของ)" : "");
                row[1] = J.B(m, "online") ? (J.B(m, "lan") ? "ออนไลน์ (แลน)" : "ออนไลน์") : "ออฟไลน์";
                for (int i = 0; i < permKeys.Length; i++) row[2 + i] = J.B(p, permKeys[i]);
                int ri = dg.Rows.Add(row);
                dg.Rows[ri].Tag = J.S(m, "id");
                if (isOwner) { dg.Rows[ri].ReadOnly = true; dg.Rows[ri].DefaultCellStyle.ForeColor = Color.Gray; }
            }
            dg.CurrentCellDirtyStateChanged += (s, e) => { if (dg.IsCurrentCellDirty) dg.CommitEdit(DataGridViewDataErrorContexts.Commit); };
            dg.CellValueChanged += (s, e) =>
            {
                if (e.RowIndex < 0 || e.ColumnIndex < 2) return;
                var r = dg.Rows[e.RowIndex];
                var perm = new Dictionary<string, object>();
                for (int i = 0; i < permKeys.Length; i++) perm[permKeys[i]] = r.Cells[2 + i].Value is bool && (bool)r.Cells[2 + i].Value;
                var id = (string)r.Tag;
                main.Run("กำลังบันทึกสิทธิ์...", () => Api.Post("/api/group/perm", J.O("group", Gid, "id", id, "perm", perm)), null);
            };
            body.Controls.Add(dg);
            body.Controls.Add(Row(B("นำเครื่องที่เลือกออกจากกลุ่ม", (s, e) =>
            {
                if (dg.SelectedRows.Count == 0) return;
                var r = dg.SelectedRows[0];
                if (r.ReadOnly) return;
                var id = (string)r.Tag;
                if (MessageBox.Show(main, "นำ \"" + r.Cells[0].Value + "\" ออกจากกลุ่ม?", "PrintLink", MessageBoxButtons.YesNo) == DialogResult.Yes)
                    main.Run("กำลังนำออก...", () => Api.Post("/api/group/remove", J.O("group", Gid, "id", id)), null);
            })));
        }
    }

    // ---------- printer page ----------
    class PrinterPanel : Panel
    {
        MainForm main; public string Gid; string printer;
        Label info = new Label { AutoSize = true, Margin = new Padding(0, 8, 0, 0) };
        Label vp = new Label { AutoSize = true, Margin = new Padding(0, 14, 0, 0), MaximumSize = new Size(680, 0) };
        Button vpBtn = new Button { Text = "สร้างเครื่องพิมพ์เสมือน", AutoSize = true, Height = 32, Margin = new Padding(0, 6, 0, 0), Visible = false };
        NumericUpDown copies = new NumericUpDown { Minimum = 1, Maximum = 50, Value = 1, Width = 70 };
        CheckBox color = new CheckBox { Text = "พิมพ์สี", AutoSize = true }, duplex = new CheckBox { Text = "พิมพ์สองหน้า", AutoSize = true };
        public PrinterPanel(MainForm m, Dictionary<string, object> g, string p)
        {
            main = m; Gid = J.S(g, "id"); printer = p;
            BackColor = Color.White; AllowDrop = true;
            var body = new FlowLayoutPanel { Dock = DockStyle.Fill, FlowDirection = FlowDirection.TopDown, WrapContents = false, Padding = new Padding(20, 14, 20, 20), AutoScroll = true };
            body.Controls.Add(new Label { Text = p, AutoSize = true, Font = new Font("Segoe UI", 16f, FontStyle.Bold) });
            body.Controls.Add(info);
            body.Controls.Add(vp);
            body.Controls.Add(vpBtn);
            vpBtn.Click += (s, e) => main.Run("กำลังสร้างเครื่องพิมพ์เสมือน — กด \"ใช่\" ในหน้าต่างของ Windows", () => Api.Post("/api/vprint/apply", null), null);
            var opts = new FlowLayoutPanel { AutoSize = true, Margin = new Padding(0, 16, 0, 0) };
            opts.Controls.AddRange(new Control[] { new Label { Text = "จำนวนชุด", AutoSize = true, Margin = new Padding(0, 6, 6, 0) }, copies, color, duplex });
            color.Margin = duplex.Margin = new Padding(16, 4, 0, 0);
            body.Controls.Add(opts);
            body.Controls.Add(new Label { AutoSize = true, ForeColor = Color.DimGray, Margin = new Padding(0, 4, 0, 0), Text = "ค่าสี/สองหน้านี้ใช้กับงานที่สั่งพิมพ์จากโปรแกรมอื่นผ่านเครื่องพิมพ์เสมือนด้วย" });
            try
            {
                var d = Api.Post("/api/print/defaults", J.O("group", Gid, "printer", printer));
                color.Checked = J.B(d, "color"); duplex.Checked = J.B(d, "duplex");
            }
            catch { }
            EventHandler save = (s, e) => { var c = color.Checked; var du = duplex.Checked; main.Run("กำลังบันทึกค่าพิมพ์...", () => Api.Post("/api/print/defaults", J.O("group", Gid, "printer", printer, "color", c, "duplex", du)), null); };
            color.CheckedChanged += save; duplex.CheckedChanged += save;
            var pick = new Button { Text = "เลือกไฟล์แล้วพิมพ์...", AutoSize = true, Height = 34, Margin = new Padding(0, 12, 0, 0) };
            pick.Click += (s, e) =>
            {
                using (var d = new OpenFileDialog { Filter = "PDF และรูปภาพ|*.pdf;*.jpg;*.jpeg;*.png", Multiselect = true })
                    if (d.ShowDialog(main) == DialogResult.OK) foreach (var f in d.FileNames) PrintFile(f);
            };
            body.Controls.Add(pick);
            var drop = new Label { Text = "หรือลากไฟล์ PDF / รูป มาวางที่นี่เพื่อพิมพ์", AutoSize = false, Width = 560, Height = 120, TextAlign = ContentAlignment.MiddleCenter, BorderStyle = BorderStyle.FixedSingle, ForeColor = Color.DimGray, Margin = new Padding(0, 16, 0, 0), BackColor = Color.FromArgb(247, 248, 250) };
            body.Controls.Add(drop);
            Controls.Add(body);
            foreach (Control c in new Control[] { this, body, drop })
            {
                c.AllowDrop = true;
                c.DragEnter += (s, e) => { e.Effect = e.Data.GetDataPresent(DataFormats.FileDrop) ? DragDropEffects.Copy : DragDropEffects.None; };
                c.DragDrop += (s, e) => { foreach (var f in (string[])e.Data.GetData(DataFormats.FileDrop)) PrintFile(f); };
            }
            Update(g);
        }

        public new void Update(Dictionary<string, object> g)
        {
            if (g == null) return;
            var st = J.L(g, "printers").FirstOrDefault(x => J.S(x, "name") == printer);
            var p = J.D(g, "my_perm");
            info.Text = string.Format("อยู่ที่เครื่อง: {0} ({1})   สถานะ: {2}{3}", J.S(g, "owner_name"), J.B(g, "online") ? "ออนไลน์" : "ออฟไลน์", st != null ? J.S(st, "status") : "-", J.B(p, "print") ? "" : "   — เครื่องนี้ไม่มีสิทธิ์พิมพ์");
            bool owner = J.B(g, "owner");
            var v = J.L(main.St, "vprinters").FirstOrDefault(x => J.S(x, "group") == Gid && J.S(x, "printer") == printer);
            if (owner) { vp.Text = "เครื่องพิมพ์นี้อยู่ในเครื่องนี้ ใช้งานได้ตามปกติจากทุกโปรแกรม"; vpBtn.Visible = false; }
            else if (v != null && J.B(v, "installed")) { vp.Text = "✓ พิมพ์จากโปรแกรมไหนก็ได้ (Word, Excel, เว็บ, PDF): เลือกเครื่องพิมพ์ชื่อ\n    " + J.S(v, "name"); vp.ForeColor = Color.FromArgb(26, 127, 55); vpBtn.Visible = false; }
            else if (!J.B(p, "print")) { vp.Text = ""; vpBtn.Visible = false; }
            else { var err = J.S(main.St, "vprint_error"); vp.Text = err != "" ? err : "กำลังเตรียมเครื่องพิมพ์เสมือนสำหรับพิมพ์จากทุกโปรแกรม (Windows จะถามยืนยันสิทธิ์ผู้ดูแลหนึ่งครั้ง)"; vp.ForeColor = Color.FromArgb(154, 103, 0); vpBtn.Visible = err != ""; }
            color.Enabled = J.B(p, "color");
            if (!color.Enabled) color.Checked = false;
        }

        void PrintFile(string f)
        {
            var ext = Path.GetExtension(f).ToLowerInvariant();
            if (ext != ".pdf" && ext != ".jpg" && ext != ".jpeg" && ext != ".png") { MessageBox.Show(main, "พิมพ์ได้เฉพาะ PDF, JPG, PNG\nไฟล์ชนิดอื่นให้เปิดในโปรแกรมของมันแล้วสั่งพิมพ์ไปที่เครื่องพิมพ์ \"PrintLink - " + printer + "\"", "PrintLink"); return; }
            main.Run("กำลังส่งงานพิมพ์ " + Path.GetFileName(f) + "...", () => Api.Post("/api/print", J.O("group", Gid, "printer", printer, "file", f, "copies", (int)copies.Value, "color", color.Checked, "duplex", duplex.Checked)), r => main.SetStatus("ส่งงานพิมพ์ " + Path.GetFileName(f) + " แล้ว"));
        }
    }

    // ---------- network file manager ----------
    class FolderView : Panel
    {
        MainForm main; string gid, folder, rootName; string path = "/";
        Stack<string> back = new Stack<string>();
        ListView lv = new ListView();
        TextBox addr = new TextBox();
        ToolStrip bar = new ToolStrip();
        ToolStripButton bBack, bUp, bUpload, bDownload, bNew, bRename, bDelete;
        ImageList icons = new ImageList { ColorDepth = ColorDepth.Depth32Bit, ImageSize = new Size(16, 16) };
        Dictionary<string, object> perm;
        int loadSeq;

        public FolderView(MainForm m, Dictionary<string, object> g, string folderId, string name)
        {
            main = m; gid = J.S(g, "id"); folder = folderId; rootName = name;
            perm = J.D(g, "my_perm");
            bar.GripStyle = ToolStripGripStyle.Hidden; bar.Padding = new Padding(4, 2, 4, 2);
            bBack = Add("ย้อนกลับ", (s, e) => { if (back.Count > 0) Go(back.Pop(), false); });
            bUp = Add("ขึ้นไป", (s, e) => GoUp());
            Add("รีเฟรช", (s, e) => Reload());
            bar.Items.Add(new ToolStripSeparator());
            bUpload = Add("อัปโหลด...", (s, e) => PickUpload());
            bDownload = Add("ดาวน์โหลด...", (s, e) => DownloadSelected());
            bNew = Add("โฟลเดอร์ใหม่", (s, e) => NewFolder());
            bRename = Add("เปลี่ยนชื่อ", (s, e) => RenameSel());
            bDelete = Add("ลบ", (s, e) => DeleteSel());
            addr.ReadOnly = true; addr.Dock = DockStyle.Top; addr.BackColor = Color.White; addr.Font = new Font("Segoe UI", 10f);
            lv.Dock = DockStyle.Fill; lv.View = View.Details; lv.FullRowSelect = true; lv.SmallImageList = icons; lv.AllowDrop = true; lv.BorderStyle = BorderStyle.None; lv.LabelEdit = false;
            lv.Columns.Add("ชื่อ", 340); lv.Columns.Add("วันที่แก้ไข", 140); lv.Columns.Add("ประเภท", 160); lv.Columns.Add("ขนาด", 100, HorizontalAlignment.Right);
            lv.DoubleClick += (s, e) => OpenSel();
            lv.KeyDown += (s, e) =>
            {
                if (e.KeyCode == Keys.Enter) OpenSel();
                else if (e.KeyCode == Keys.Back) GoUp();
                else if (e.KeyCode == Keys.Delete) DeleteSel();
                else if (e.KeyCode == Keys.F2) RenameSel();
                else if (e.KeyCode == Keys.F5) Reload();
            };
            lv.DragEnter += (s, e) => { e.Effect = e.Data.GetDataPresent(DataFormats.FileDrop) && J.B(perm, "upload") ? DragDropEffects.Copy : DragDropEffects.None; };
            lv.DragOver += (s, e) => { e.Effect = e.Data.GetDataPresent(DataFormats.FileDrop) && J.B(perm, "upload") ? DragDropEffects.Copy : DragDropEffects.None; };
            lv.DragDrop += (s, e) => UploadFiles((string[])e.Data.GetData(DataFormats.FileDrop));
            lv.ItemDrag += (s, e) => DragOut();
            lv.SelectedIndexChanged += (s, e) => UpdateButtons();
            var menu = new ContextMenuStrip();
            menu.Items.Add("เปิด", null, (s, e) => OpenSel());
            menu.Items.Add("ดาวน์โหลด...", null, (s, e) => DownloadSelected());
            menu.Items.Add("เปลี่ยนชื่อ", null, (s, e) => RenameSel());
            menu.Items.Add("ลบ", null, (s, e) => DeleteSel());
            menu.Items.Add(new ToolStripSeparator());
            menu.Items.Add("โฟลเดอร์ใหม่", null, (s, e) => NewFolder());
            menu.Items.Add("อัปโหลด...", null, (s, e) => PickUpload());
            menu.Items.Add("รีเฟรช", null, (s, e) => Reload());
            lv.ContextMenuStrip = menu;
            Controls.Add(lv); Controls.Add(addr); Controls.Add(bar);
            Shell.Ensure(icons, ":dir");
            Go("/", false);
        }

        ToolStripButton Add(string t, EventHandler h) { var b = new ToolStripButton(t); b.Click += h; bar.Items.Add(b); return b; }

        void UpdateButtons()
        {
            bool sel = lv.SelectedItems.Count > 0;
            bBack.Enabled = back.Count > 0; bUp.Enabled = path != "/";
            bUpload.Enabled = J.B(perm, "upload"); bNew.Enabled = J.B(perm, "upload");
            bDownload.Enabled = sel && J.B(perm, "download");
            bRename.Enabled = lv.SelectedItems.Count == 1 && J.B(perm, "upload") && J.B(perm, "delete");
            bDelete.Enabled = sel && J.B(perm, "delete");
        }

        string Child(string name) { return (path == "/" ? "" : path) + "/" + name; }

        void GoUp() { if (path == "/") return; var p = path.Substring(0, path.LastIndexOf('/')); Go(p == "" ? "/" : p, true); }

        void Go(string p, bool remember)
        {
            if (remember) back.Push(path);
            path = p;
            addr.Text = "  " + rootName + (path == "/" ? "" : path.Replace("/", " › ").Insert(0, ""));
            Reload();
        }

        public void Reload()
        {
            if (!J.B(perm, "browse")) { lv.Items.Clear(); main.SetStatus("เครื่องนี้ไม่มีสิทธิ์เปิดดูไฟล์ในโฟลเดอร์นี้"); UpdateButtons(); return; }
            int seq = ++loadSeq;
            string p = path;
            lv.Items.Clear();
            lv.Items.Add(new ListViewItem("กำลังโหลด...") { ForeColor = Color.Gray });
            UpdateButtons();
            main.SetStatus("กำลังเปิดโฟลเดอร์...");
            var th = new Thread(() =>
            {
                object res = null; Exception err = null;
                try { res = Api.Post("/api/fs/list", J.O("group", gid, "folder", folder, "path", p)); } catch (Exception ex) { err = ex; }
                try
                {
                    main.BeginInvoke(new Action(() =>
                    {
                        if (seq != loadSeq || IsDisposed) return;
                        lv.BeginUpdate(); lv.Items.Clear();
                        if (err != null) { lv.Items.Add(new ListViewItem(err.Message) { ForeColor = Color.Firebrick }); main.SetStatus(err.Message); }
                        else
                        {
                            int n = 0;
                            foreach (var o in (IEnumerable)res)
                            {
                                var e = (Dictionary<string, object>)o;
                                string name = J.S(e, "name"); bool dir = J.B(e, "dir");
                                string key = Shell.Key(name, dir);
                                Shell.Ensure(icons, key);
                                var it = new ListViewItem(new[] { name, J.Time(J.N(e, "mtime")), Shell.Type(key), dir ? "" : J.Size(J.N(e, "size")) }, key) { Tag = e };
                                lv.Items.Add(it); n++;
                            }
                            main.SetStatus(n + " รายการ");
                        }
                        lv.EndUpdate(); UpdateButtons();
                    }));
                }
                catch { }
            });
            th.IsBackground = true; th.Start();
        }

        List<Dictionary<string, object>> Selected() { return lv.SelectedItems.Cast<ListViewItem>().Select(i => i.Tag as Dictionary<string, object>).Where(x => x != null).ToList(); }

        void OpenSel()
        {
            var s = Selected();
            if (s.Count != 1) return;
            if (J.B(s[0], "dir")) { Go(Child(J.S(s[0], "name")), true); return; }
            if (!J.B(perm, "download")) { main.SetStatus("ไม่มีสิทธิ์ดาวน์โหลด"); return; }
            var tmp = Path.Combine(Path.GetTempPath(), "PrintLink", "open", Guid.NewGuid().ToString("N").Substring(0, 8));
            Directory.CreateDirectory(tmp);
            Fetch(new[] { Child(J.S(s[0], "name")) }, tmp, files => { try { Process.Start(files[0]); } catch (Exception ex) { MessageBox.Show(main, ex.Message); } });
        }

        // Fetch downloads remote files into dir and calls done with the local paths.
        void Fetch(string[] remote, string dir, Action<string[]> done) { Fetch(remote, new bool[remote.Length], dir, done); }
        void Fetch(string[] remote, bool[] isDir, string dir, Action<string[]> done)
        {
            main.Run("กำลังดาวน์โหลด...", () =>
            {
                var ids = new List<string>();
                for (int k = 0; k < remote.Length; k++) ids.Add(J.S(Api.Post("/api/fs/download", J.O("group", gid, "folder", folder, "path", remote[k], "dest", dir, "dir", isDir[k])), "id"));
                var paths = new List<string>();
                var until = DateTime.Now.AddMinutes(30);
                while (paths.Count < ids.Count && DateTime.Now < until)
                {
                    Thread.Sleep(400);
                    paths.Clear();
                    var st = Api.State();
                    foreach (var t in J.L(st, "transfers"))
                    {
                        if (!ids.Contains(J.S(t, "id"))) continue;
                        if (J.S(t, "state") == "error") throw new ApiError(J.S(t, "name") + ": " + J.S(t, "msg"));
                        if (J.S(t, "state") == "done") paths.Add(J.S(t, "local"));
                    }
                }
                if (paths.Count < ids.Count) throw new ApiError("ดาวน์โหลดไม่ทัน ลองใหม่อีกครั้ง");
                return paths.ToArray();
            }, r => { if (done != null) done((string[])r); });
        }

        void DownloadSelected()
        {
            var s = Selected();
            if (s.Count == 0) return;
            using (var d = new FolderBrowserDialog { Description = "เลือกที่เก็บไฟล์ที่ดาวน์โหลด", SelectedPath = Environment.GetFolderPath(Environment.SpecialFolder.MyDocuments) })
            {
                if (d.ShowDialog(main) != DialogResult.OK) return;
                Fetch(s.Select(x => Child(J.S(x, "name"))).ToArray(), s.Select(x => J.B(x, "dir")).ToArray(), d.SelectedPath, files => main.SetStatus("ดาวน์โหลดเสร็จ " + files.Length + " รายการ ไปที่ " + d.SelectedPath));
            }
        }

        void DragOut()
        {
            if (!J.B(perm, "download")) return;
            var s = Selected();
            if (s.Count == 0) return;
            var tmp = Path.Combine(Path.GetTempPath(), "PrintLink", "drag", Guid.NewGuid().ToString("N").Substring(0, 8));
            Directory.CreateDirectory(tmp);
            Fetch(s.Select(x => Child(J.S(x, "name"))).ToArray(), s.Select(x => J.B(x, "dir")).ToArray(), tmp, files =>
            {
                main.SetStatus("ดาวน์โหลดเสร็จ — ลากไปวางที่ปลายทางได้เลย");
                var data = new DataObject(DataFormats.FileDrop, files);
                lv.DoDragDrop(data, DragDropEffects.Copy);
            });
        }

        void PickUpload()
        {
            if (!J.B(perm, "upload")) return;
            using (var d = new OpenFileDialog { Multiselect = true, Title = "เลือกไฟล์ที่จะอัปโหลด" })
                if (d.ShowDialog(main) == DialogResult.OK) UploadFiles(d.FileNames);
        }

        void UploadFiles(string[] files)
        {
            if (!J.B(perm, "upload")) { MessageBox.Show(main, "เครื่องนี้ไม่มีสิทธิ์อัปโหลดในโฟลเดอร์นี้", "PrintLink"); return; }
            var list = files.Where(f => File.Exists(f) || Directory.Exists(f)).ToList();
            if (list.Count == 0) return;
            string p = path;
            main.Run("กำลังอัปโหลด...", () =>
            {
                var ids = new List<string>();
                foreach (var f in list) ids.Add(J.S(Api.Post("/api/fs/upload", J.O("group", gid, "folder", folder, "path", p, "local", f)), "id"));
                var until = DateTime.Now.AddHours(2);
                while (DateTime.Now < until)
                {
                    Thread.Sleep(500);
                    int done = 0;
                    foreach (var t in J.L(Api.State(), "transfers"))
                    {
                        if (!ids.Contains(J.S(t, "id"))) continue;
                        if (J.S(t, "state") == "error") throw new ApiError(J.S(t, "name") + ": " + J.S(t, "msg"));
                        if (J.S(t, "state") == "done") done++;
                    }
                    if (done == ids.Count) return done;
                }
                throw new ApiError("อัปโหลดใช้เวลานานเกินไป");
            }, r => { main.SetStatus("อัปโหลดเสร็จ " + r + " ไฟล์"); Reload(); });
        }

        void NewFolder()
        {
            if (!J.B(perm, "upload")) return;
            var n = Ask.Text(main, "โฟลเดอร์ใหม่", "ชื่อโฟลเดอร์", "โฟลเดอร์ใหม่");
            if (n == null) return;
            var p = Child(n);
            main.Run("กำลังสร้างโฟลเดอร์...", () => Api.Post("/api/fs/op", J.O("group", gid, "op", "mkdir", "folder", folder, "path", p)), r => Reload());
        }

        void RenameSel()
        {
            var s = Selected();
            if (s.Count != 1 || !J.B(perm, "upload") || !J.B(perm, "delete")) return;
            var old = J.S(s[0], "name");
            var n = Ask.Text(main, "เปลี่ยนชื่อ", "ชื่อใหม่", old);
            if (n == null || n == old) return;
            var p = Child(old);
            main.Run("กำลังเปลี่ยนชื่อ...", () => Api.Post("/api/fs/op", J.O("group", gid, "op", "rename", "folder", folder, "path", p, "to", n)), r => Reload());
        }

        void DeleteSel()
        {
            var s = Selected();
            if (s.Count == 0 || !J.B(perm, "delete")) return;
            var msg = s.Count == 1 ? "ลบ \"" + J.S(s[0], "name") + "\" ออกจากเครื่องของเจ้าของกลุ่ม?" : "ลบ " + s.Count + " รายการ ออกจากเครื่องของเจ้าของกลุ่ม?";
            if (MessageBox.Show(main, msg + "\nลบแล้วกู้คืนไม่ได้", "ลบ", MessageBoxButtons.YesNo, MessageBoxIcon.Warning) != DialogResult.Yes) return;
            var paths = s.Select(x => Child(J.S(x, "name"))).ToList();
            main.Run("กำลังลบ...", () => { foreach (var p in paths) Api.Post("/api/fs/op", J.O("group", gid, "op", "del", "folder", folder, "path", p)); return null; }, r => Reload());
        }
    }
}
