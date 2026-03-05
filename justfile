binary := "cleanDiff"
install_path := "/usr/local/bin"

build:
    go build -o {{binary}}

install: build
    sudo cp {{binary}} {{install_path}}/
    codesign -s - {{install_path}}/{{binary}}

clean:
    rm -f {{binary}}

test:
    go test -v
