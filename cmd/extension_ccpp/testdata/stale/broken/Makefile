# The build needs a generated header no rule makes, so make stops before
# it prints a compile command.
app: main.o gen.h
	$(CC) -o app main.o

main.o: main.c
	$(CC) -Iinclude -c main.c -o main.o
