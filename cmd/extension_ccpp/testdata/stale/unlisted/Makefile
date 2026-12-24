# compile_commands.json predates tool/tool.c, so it lists main.c only.
app: main.o tool/tool.o
	$(CC) -o $@ main.o tool/tool.o

main.o: main.c
	$(CC) -c main.c -o main.o

tool/tool.o: tool/tool.c
	$(CC) -Itool/include -c tool/tool.c -o tool/tool.o
