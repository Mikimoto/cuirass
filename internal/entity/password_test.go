//go:build test

package entity

import (
	"encoding/json"
	"math/rand/v2"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

const pwMark = "[REDACTED:password]"

func TestRedactPassword(t *testing.T) {
	// 每筆的 § 是要遮的值
	for _, c := range []struct{ in, secret string }{
		// 分隔符號與鍵名
		{"password: §", "hunter2"},
		{"Password:§", "hunter2"},
		{"db_password = \"§\"", "hunter2"},
		{"db_password := `§`", "a b"},
		{"POSTGRES_PASSWORD: §", "hunter2"},
		{"spring.datasource.password=§", "hunter2"},
		{"dbPassword: '§',", "it, is"},
		{"'password' => '§'", "hunter2"},
		{"config['password'] = '§'", "hunter2"},
		{"{'user': 'bob', 'password': '§'}", "hunter2"},
		{"{user: bob, password: §}", "hunter2"},
		{"connect(user=bob, password=§)", "hunter2"},
		{"password: str = \"§\"", "hunter2"},
		{"const password?: string = '§';", "hunter2"},
		{"password: str | None = '§'", "hunter2"},
		{"password: Optional[str] = \"§\"", "hunter2"},
		{"password: SecretStr = \"§\"", "hunter2"},
		{"if password == \"§\":", "hunter2"},
		{"if password != '§':", "hunter2"},
		{":password => '§'", "hunter2"},
		{"ALTER USER bob WITH PASSWORD '§';", "hunter2"},
		{"connect(password=§)", "admin"},
		{"password: §", "changeme"},
		// 自動安全檢查找到的:值像程式碼,但不是
		{"password: § user = 'bob'", "Hunter2"},
		{"password: §", "aB(xKz"},
		{"password: §", "Xk<vq"},
		{"password: §", "aB[xKz"},
		{"password: §", "aB{xKz"},
		{"password: §", "(xKz9"},
		{"password: §", "<xKz9"},
		{"password: §", "[xKz9"},
		{"password => §", "hunter2"},
		{"[password] => §", "hunter2"},
		{"[Password]: §", "hunter2"},
		{"password: §", "!@#$%^&*"},
		{"--password §", "!!!!"},
		{"password: §]", "abc(def"},
		{"password: str= '§'", "hunter2"},
		{"password: str='§'", "!x"},
		{"password: str|None= '§'", "hunter2"},
		{"config[:password] = '§'", "hunter2"},
		{"user[password]=§", "hunter2"},
		{"\"password: §\"", "c2VjcmV0cGE="},
		{"password => password === '§'", "x1"},
		{"password: §", "Summer(2024)!"},
		{"password: §", "aB[x9]Kz!7"},
		{"password: §", "Xk<v9>Qz"},
		{"password: §", "(abc)Xyz9!"},
		{"password: §", "{abc}Secret9"},
		{"user: bob | password: § | role = 'admin'", "hunter2"},
		{"password: §", "New!"},
		{"password: §)", "Passw0rd(1"},
		{"password: §", "hunter2("},
		{"password: §}", "{Secret9!x"},
		{"password: §", "aB(x)@9z"},
		{"password: §", "%a!Kz9xQ"},
		{"password: §]", "hunter2[1"},
		{"password: §,", "Kx9(vQ2z"},
		{"password: §", "Winter{x"},
		{"1,\"password: \"\"§\"\"\",x", "hunter2"},
		{"\"{\"\"password\"\":\"\"§\"\"}\"", "hunter2"},
		{"password: str = b'§'", "hunter2"},
		{"DB_PASSWORD: &str = '§';", "hunter2"},
		{"let password: String? = '§'", "hunter2"},
		{"ALTER USER bob PASSWORD '§';", "it''s"},
		{"password: §", "correct.horse.battery.staple"},
		{"passphrase: §", "hunter2"},
		{"MYSQL_PWD: §", "hunter2"},
		{"**Password:** §", "hunter2"},
		{"**Password**: `§`", "hunter2"},
		{"password：§", "hunter2"},
		{"https://h/login?password=§", "a&user=b"},
		// 型別與預設值之間是 tab
		{"password: str =\t\"§\"", "hunter2"},
		{"password: str\t= \"§\"", "hunter2"},
		{"password: str\t|\tNone\t=\t'§'", "hunter2"},
		{"password: str=\t'§'", "hunter2"},
		// 前面的撇號、外層字串的引號不是提示文字的開頭
		{"User's password: '§'", ")hunter2"},
		{"User's password: '§'", " hunter2"},
		{"the users' password: '§'", " hunter2"},
		{"José's password: '§'", ")hunter2"},
		{`cmd := "password = \"§\""`, " )hunter2"},
		{`cmd = 'User\'s password: \'§\''`, ")hunter2"},
		{`path = "C:\\Users\\"; password = "§"`, " hunter2"},
		{`{dir: "C:\\temp\\", password: "§"}`, ")hunter2"},
		{`sep = '\\'; password = '§' x`, ")hunter2"},
		{`cmd := "p = \"C:\\\\\"; password = \"§\""`, ")hunter2"},
		// 看程式碼的範圍剛好切在括號後面:範圍的結尾不是值的結尾
		{"password: §", strings.Repeat("a", 298) + "()hunter2"},
		{"password: §", strings.Repeat("a", 299) + "(hunter2"},
		{"password: §", strings.Repeat("a", 298) + "[,hunter2"},
		// Python 字串的字首,大小寫都算
		{"password: str = R\"§\"", "hunter2"},
		{"password: bytes = rb\"§\"", "hunter2"},
		{"password: str|None= Rb'§'", "hunter2"},
		{"password = b\"§\"", "!hunter2"},
		{"password = b\"§\"", "hunter2"},
		{"password = bR'§' x", " hunter2"},
		{"password=F'§')", ")hunter2"},
		{"password = b\"§\"", `""hunter2""`},
		{"if password == b\"§\":", "hunter2"},
		{"if password != Rb'§':", "hunter2"},
		{"{b'password': b'§'}", "!hunter2"},
		{`cmd = "password = b\"§\""`, "!hunter2"},
		// 引號是外層字串的結尾,b、rb 是密碼本身
		{`echo "password: §" x`, "b"},
		{`echo "password: §", x`, "rb"},
		// 旗標
		{"mytool --password § --user bob", "hunter2"},
		{"mytool --password=§", "hunter2"},
		{"mytool --db-password '§' x", "a b"},
		// 值裡的符號
		{"password: §", `ab"cd,ef;gh)i`},
		{"password: §", `ab\cd`},
		{"password: \"§\" x", `a\"b`},
		{"password: \"§", "no end quote"},
		{"f('password': '§')", "+)x"},
		{"password: \"§\"", "+x"},
		{"password: §\nuser: bob", "hunter2"},
		{"password=§\r\nuser=bob", "hunter2"},
		// 值長得像程式碼但不是
		{"password: §", "Str0ng"},
		{"password: §", "password123"},
		{"password: §", "$ecret"},
		{"password: §", "aB3(x9Kz"},
	} {
		in, want := strings.Replace(c.in, "§", c.secret, 1), strings.Replace(c.in, "§", pwMark, 1)
		if got, n := RedactCount(in, nil); got != want || n != 1 {
			t.Errorf("%q:\n  得到 %q(%d 筆)\n  預期 %q", in, got, n, want)
		}
		// 同一段文字放進 JSON 字串:只有值不見,仍是合法 JSON。\" 在字串裡再跳脫一次,一樣要對得到
		b, _ := Stringify(map[string]string{"out": in})
		got, n := RedactCount(string(b), nil)
		var m map[string]string
		if err := json.Unmarshal([]byte(got), &m); err != nil || m["out"] != want || n != 1 {
			t.Errorf("JSON %s:\n  得到 %s(%d 筆,%v)\n  預期 %q", b, got, n, err, want)
		}
	}
}

func TestRedactPasswordKeeps(t *testing.T) {
	for _, in := range []string{
		"password", "forgot password? click here", "password_hash: abc", "passwords: 3", "/etc/passwd", "PASSWORD_FILE: /run/x",
		"password: str, name: str", "password?: string | null;", "password string", "password: Optional[str] = None",
		"password = os.getenv('DB_PW')", "password: process.env.DB_PASSWORD", "password = os.environ['X']", "password=password", "self.password = new_password",
		"password: ${DB_PASSWORD}", "password: {{ .Values.db }}", "password: ${{ secrets.X }}", "password = \"${var.x}\"", "password=$DB_PASSWORD", "password = :password", "password = ?",
		`f"password={pw}"`, `"password: %s"`, "password: <your password>", "password: ********", "password: \"\"", "password:", "password: |",
		`getpass("Password: ")`, "getpass('Password: ')", "getpass(f'Password: ')", "x\n'Password: ')", `path = "C:\\"; pw = getpass("Password: ")`, `sep = '\\'; pw = input('Password: ')`, `wprintf(L"Password: ");`, `read -sp"Password: " pw`, `bash -c "getpass(\"Password: \")"`, "password = " + strings.Repeat("a", 298) + "()", "password: str\t= None", `password = b""`, `password = f"{pw}"`, `password = b"[REDACTED]"`, `print("password: " + x, "y")`, `print("password:", x, "y")`, "using password: YES", "if password != confirm:", "if password == nil {",
		"--password string   login password", "--password PASSWORD", "use --password to log in", "add_argument('--password', help='x')",
		"PWD=/Users/me", "pwd: ~/src", "OLDPWD=/tmp", "pwd := os.Getwd()", "Password: &opts.Password,", "password := []byte(x)", "passwd := Data{",
		"def f(password=None):", "<label>Password:</label>", "password = (a, b)", `"password": ["This field is required."]`, "password: []byte", "password: Option<String>,", "password: &str,",
		`mysql --password="$MYSQL_PW" x`, "password=\"$1\"", "password=$1", "setState({ password: e.target.value })", "password = user.password_hash", "password = await getPassword()", "password: new FormControl('')", "password => password.length >= 8", "password => !password.trim()", "password => {", "$password = md5($_POST['password']);", "password = sha256(raw)", "password = base64.b64encode(x)", "password = generate_password(length=12)", "password = fn(a + b)", "password = params[:password]", "'password' => $this->password,", "$user->password = $request->password;", "password = args->password;", "'password' => bcrypt($request->password),", "password = $request->get('x')", "password: items.map(x => x.y)", "'password' => Hash::make($request->password),", "let password = env::var(\"DB_PASSWORD\")?;", "const char* password = std::getenv(\"P\");", "password = Config::password;", "[forgot password]: https://x/reset", "[password]: /reset", "[password]", "[password] x", "password]", "password: <%= ENV['P'] %>", "password: ****", "password=$@ ", "password: ########", "password: <!-- -->", "password: {%- if x %}", "password = f(a > b)", "password = f(a < b)", `bash -c "password=$(cat \"$f\")"`, `cmd := "password = getenv(\"X\")"`, "password: (leave blank if you don't want to change)", "--password '$password'", "password = foo(\n  a)", "password: Map<string, string>", "url = `u:password={pw}@h`", "password: List[str]", "Password: &Data{}", "password = <T>(x: T)", "password = foo(a, b)", "password = form.fields.value,", "'password ' + x + 'y'", `<input type="password" name="x">`,
	} {
		if got, n := RedactCount(in, nil); got != in || n != 0 {
			t.Errorf("%q 被改成 %q(%d 筆)", in, got, n)
		}
		b, _ := Stringify(map[string]string{"out": in})
		if got := Redact(string(b)); got != string(b) {
			t.Errorf("JSON %s 被改成 %s", b, got)
		}
	}
	// 別的規則遮過的值不再換
	if got, n := RedactCount(`DB_PASSWORD=x {"password":"y"} password: ghp_`+strings.Repeat("a", 36), nil); got != `DB_PASSWORD=[REDACTED:env] {"password":"[REDACTED:json-secret]"} password: [REDACTED:api-key]` || n != 3 {
		t.Errorf("%q(%d 筆)", got, n)
	}
}

// 有字首的引號後面緊接的字也是值的一部分。
func TestRedactPasswordGlued(t *testing.T) {
	for in, want := range map[string]string{
		`password = b"abc"b"!def" x`:  `password = b"` + pwMark + `"b"` + pwMark + `" x`,
		`password: u'Kq'8x! y`:        `password: u'` + pwMark + `'` + pwMark + ` y`,
		`--password r"ab"cd ef`:       `--password r"` + pwMark + `"` + pwMark + ` ef`,
		`password: str = b"ab"r"cd"`:  `password: str = b"` + pwMark + `"r"` + pwMark + `"`,
		`password = b"ab".decode() x`: `password = b"` + pwMark + `".decode() x`,
	} {
		if got := Redact(in); got != want {
			t.Errorf("%q:\n  得到 %q\n  預期 %q", in, got, want)
		}
		b, _ := Stringify(map[string]string{"out": in})
		var m map[string]string
		if err := json.Unmarshal([]byte(Redact(string(b))), &m); err != nil || m["out"] != want {
			t.Errorf("JSON %s:\n  得到 %q(%v)\n  預期 %q", b, m["out"], err, want)
		}
	}
}

func TestRedactPasswordGluedStack(t *testing.T) {
	defer debug.SetMaxStack(debug.SetMaxStack(1 << 20)) // 用遞迴寫會超過 1 MB,整個程式中止
	in := "password=" + strings.Repeat("b'a'", 100_000)
	if got := Redact(in); strings.Contains(got, "'a'") {
		t.Error("後面的值沒有遮")
	}
}

func TestRedactPasswordStructure(t *testing.T) {
	for _, c := range [][2]string{
		// JSON 字串以提示文字結尾:不能吃掉結構
		{`{"a":"password: ","b":"c"}`, `{"a":"password: ","b":"c"}`},
		{`{"a":"password: x","b":"c"}`, `{"a":"password: ` + pwMark + `","b":"c"}`},
		{`{"a":"password: x\nuser: \"bob\""}`, `{"a":"password: ` + pwMark + `\nuser: \"bob\""}`},
		{`{"a":"password: \u4e2dx"}`, `{"a":"password: ` + pwMark + `"}`},
		{`{"ssh_passphrase" : "x y","n":["a"]}`, `{"ssh_passphrase" : "` + pwMark + `","n":["a"]}`},
		{`{"password":"ab\"cd ef","b":"c"}`, `{"password":"` + pwMark + `","b":"c"}`},
		{`{"passphrase":{"a":"b"},"passphrase":["c"],"passphrase":null,"d":"e"}`, `{"passphrase":{"a":"b"},"passphrase":["c"],"passphrase":null,"d":"e"}`},
		{`{"password":12345}`, `{"password":12345}`},
		// JSON 包 JSON 包 JSON
		{`{"a":"{\"b\":\"{\\\"password\\\":\\\"x\\\",\\\"c\\\":1}\"}"}`, `{"a":"{\"b\":\"{\\\"password\\\":\\\"` + pwMark + `\\\",\\\"c\\\":1}\"}"}`},
		// JSONL
		{"log\n" + `{"a":"password: "}` + "\n" + `{"a":"--password x"}` + "\npassword: y", "log\n" + `{"a":"password: "}` + "\n" + `{"a":"--password ` + pwMark + `"}` + "\npassword: " + pwMark},
		{"password=a password=b", "password=" + pwMark + " password=" + pwMark},
		{"password: str = getpass()  password=b", "password: str = getpass()  password=" + pwMark},
	} {
		if got := Redact(c[0]); got != c[1] {
			t.Errorf("%s:\n  得到 %s\n  預期 %s", c[0], got, c[1])
		}
	}
	// 網頁換行與沒見過的型別:多遮一點,密碼不留
	for _, in := range []string{`Password: aws.String("h]hunter2}vJ*m"),`, `password = SecretStr("hunter2)x")`, `password = ["p@ss(hunter2"]`, "password: (x>hunter2<z1)", "Password: hunter2<br>", "<p>Password: hunter2</p>", "Password: changeme<br><br>Thanks changeme2", "Password: XYchangeme<br>", "Password: XYchangeme<BR>", "password: SecureString = \"hunter2\"", "password: pydantic.SecretStr = \"hunter2\"", `{"passphrase":"${hunter2}"}`} {
		if got := Redact(in); strings.Contains(got, "hunter2") || strings.Contains(got, "changeme<") {
			t.Errorf("%q 留下 %q", in, got)
		}
	}
	// 設定金鑰是值的一部分:整個值都不留
	if got, _ := RedactWith("password: abc-cfgkey-def", SecretReplacer([]string{"cfgkey"})); strings.Contains(got, "abc") || strings.Contains(got, "def") {
		t.Errorf("留下 %q", got)
	}
}

// 隨機拼湊:只會比其他規則多遮、合法 JSON 仍合法。
func TestRedactPasswordRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	parts := []string{"password", "PASSWORD", "db_pwd", "--password", ": ", "=", " = ", ":=", "==", "=>", " ", "\t", "\n", "\r\n", `"`, "'", "`", `\`, `\"`, `\\`, `\n`, `\t`, `\u0061`, ",", ")", "]", "}", "{", "[", "(", "$", "%s", "str", "a", "x9", "中", "\u3000", "\xff", "**", "a@corp.com", "[REDACTED]", "KEY=", "u://a:b@c", "-----BEGIN PRIVATE KEY-----"}
	all := DefaultRedactPatterns()
	all = all[:slices.IndexFunc(all, func(p RedactPattern) bool { return p.Name == "password" })+1]
	old := all[:len(all)-1]
	for range 50_000 {
		var b strings.Builder
		for range r.IntN(12) {
			b.WriteString(parts[r.IntN(len(parts))])
		}
		s := b.String()
		switch r.IntN(3) {
		case 0:
			j, _ := Stringify(map[string]any{"a": s, "b": []string{s}, s: 1})
			s = string(j)
		case 1:
			j, _ := Stringify([]string{s})
			s = "x\n" + string(j) + "\n" + s
		}
		before, _ := RedactCount(s, old)
		out, _ := RedactCount(s, all)
		if json.Valid([]byte(before)) && !json.Valid([]byte(out)) {
			t.Fatalf("JSON 壞掉:%q\n規則前 %q\n規則後 %q", s, before, out)
		}
		// 一整段一整段拿掉標記後,剩下的字是原本剩下的字的子序列
		rest := strings.ReplaceAll(before, pwMark, "")
		for _, c := range []byte(strings.ReplaceAll(out, pwMark, "")) {
			i := strings.IndexByte(rest, c)
			if i < 0 {
				t.Fatalf("露出更多:%q\n規則前 %q\n規則後 %q", s, before, out)
			}
			rest = rest[i+1:]
		}
	}
}

func TestRedactPasswordLinear(t *testing.T) {
	const size = 400_000
	for _, unit := range []string{"password::", "password:", "$password:", "password->", "a.password:", "password=>", "password", "password ", "password=", "password:\"", "password: 'a", "--password ", ")", ",", "]}", "[REDACTED]", "[REDACTED)", "password: str=", "password: A<b", "password=\"\"a", "password: a =", "password: {a:", "password=f(a", "password=''", "password=b'", "b'a'", "password=b'a'b'a'", "password=b'a'", "password=b' ", "password: str=Rb\"", "password: a[]", "password=(", "password: Aa ", "password: a|", "password: a[", "password=a[b", "password=(a", "password=a<b ", "password: a.", "password '", "password=f(", "password=<a ", "password: str ", "password: str\t", "'s password: ' ", "password=\\", "pwd", "pwd=\"\"", "-", " ", "password\\\\"} {
		body := "password: " + strings.Repeat(unit, size/len(unit))
		b, _ := json.Marshal(body)
		mark := "password: x[REDACTED:" + strings.Repeat("a", size/2) + strings.Repeat(")", size/2)
		for _, s := range []string{body, string(b), mark} {
			start := time.Now()
			Redact(s)
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("%q × %d 花了 %v", unit, size/len(unit), d)
			}
		}
	}
}
