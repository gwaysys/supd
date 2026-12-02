module github.com/gwaysys/supd

go 1.10

require (
	github.com/gorilla/mux v1.7.3
	github.com/gwaylib/errors v0.0.0-20190718041537-e442aeb61900
	github.com/hpcloud/tail v1.0.0
	github.com/jessevdk/go-flags v1.4.0
	github.com/kardianos/osext v0.0.0-20190222173326-2bc1f35cddc0 // indirect
	github.com/ochinchina/go-daemon v0.1.5
	github.com/ochinchina/go-reaper v0.0.0-20181016012355-6b11389e79fc
	github.com/sirupsen/logrus v1.8.3
	github.com/smartystreets/goconvey v1.8.1 // indirect
	gopkg.in/fsnotify.v1 v1.4.7 // indirect
	gopkg.in/go-ini/ini.v1 v1.46.0
	gopkg.in/ini.v1 v1.62.0
	gopkg.in/tomb.v1 v1.0.0-20141024135613-dd632973f1e7 // indirect
)

// 固定到与 go1.10 兼容的最后版本，避免 MVS 拉高到使用新语法/新 API 的版本。
replace (
	golang.org/x/sys => golang.org/x/sys v0.0.0-20190425145619-16072639606e
	gopkg.in/ini.v1 => gopkg.in/ini.v1 v1.46.0
)
