app: main.o lib.o
	$(CC) -o $@ main.o lib.o

main.o: main.c
	$(CC) -c main.c -o main.o

lib.o: lib.c
	$(CC) -c lib.c -o lib.o
